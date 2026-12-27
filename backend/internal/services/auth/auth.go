package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/trakrf/platform/backend/internal/models/auth"
	"github.com/trakrf/platform/backend/internal/models/organization"
	"github.com/trakrf/platform/backend/internal/models/user"
	"github.com/trakrf/platform/backend/internal/services/email"
	"github.com/trakrf/platform/backend/internal/storage"
)

type Service struct {
	db          *pgxpool.Pool
	storage     *storage.Storage
	emailClient *email.Client
}

// NewService creates a new authentication service instance.
func NewService(db *pgxpool.Pool, storage *storage.Storage, emailClient *email.Client) *Service {
	return &Service{
		db:          db,
		storage:     storage,
		emailClient: emailClient,
	}
}

// Signup registers a new user with a new org in a single transaction.
// If InvitationToken is provided, user is added to invited org without creating a personal org.
func (s *Service) Signup(ctx context.Context, request auth.SignupRequest, userAgent, ip string, hashPassword func(string) (string, error), generateJWT func(int, string, *int, time.Time) (string, error)) (*auth.AuthResponse, error) {
	passwordHash, err := hashPassword(request.Password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}

	// Handle invitation-based signup
	if request.InvitationToken != nil && *request.InvitationToken != "" {
		return s.signupWithInvitation(ctx, request, passwordHash, userAgent, ip, generateJWT)
	}

	// TRA-970: steer casual/random visitors off non-prod sites. Self-service signup
	// on any env except production / local dev / CI requires a deliberate non-prod
	// acknowledgment; without it the handler returns a 403 that points the visitor
	// to production. With it (the frontend's explicit "continue on this sandbox"
	// opt-in) signup proceeds — this is a warn-and-steer speed bump, not a hard
	// wall. Invitation-based signup above is exempt entirely.
	if !signupAllowedInEnv(os.Getenv("APP_ENV")) && !request.AcknowledgeNonProd {
		return nil, ErrSignupNotAllowed
	}

	// Standard signup: create user + personal org
	orgName := strings.TrimSpace(request.OrgName)
	orgIdentifier := slugifyOrgName(orgName)

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// TRA-971: persist the contact person's real name and phone (self-service
	// signup requires them). Previously name was a copy of the email.
	var usr user.User
	userQuery := `
		INSERT INTO trakrf.users (email, name, phone, password_hash)
		VALUES (lower($1), $2, $3, $4)
		RETURNING id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at
	`
	err = tx.QueryRow(ctx, userQuery, request.Email, request.Name, request.Phone, passwordHash).Scan(
		&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
		&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint") {
			return nil, fmt.Errorf("email already exists")
		}
		return nil, fmt.Errorf("failed to create user: %w", err)
	}

	// Create organization with user-provided name and a 1-month trial expiry.
	// Invitation-based signup (signupWithInvitation) and internal CreateOrgWithAdmin
	// leave subscription_expires_at NULL (perpetual). Only this self-service path sets it.
	//
	// TRA-971: also persist the company website and seed owner_user_id to the
	// creating user (the org owner). owner_user_id is immutable in v1; the full
	// transfer/reassign lifecycle is TRA-1004.
	var org organization.Organization
	orgQuery := `
		INSERT INTO trakrf.organizations (name, identifier, website, owner_user_id, subscription_expires_at)
		VALUES ($1, $2, $3, $4, now() + interval '1 month')
		RETURNING id, name, identifier, metadata, valid_from, valid_to, is_active, created_at, updated_at, subscription_expires_at
	`
	err = tx.QueryRow(ctx, orgQuery, orgName, orgIdentifier, request.Website, usr.ID).Scan(
		&org.ID, &org.Name, &org.Identifier, &org.Metadata,
		&org.ValidFrom, &org.ValidTo, &org.IsActive,
		&org.CreatedAt, &org.UpdatedAt, &org.SubscriptionExpiresAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint") {
			return nil, fmt.Errorf("organization identifier already taken")
		}
		return nil, fmt.Errorf("failed to create organization: %w", err)
	}

	orgUserQuery := `
		INSERT INTO trakrf.org_users (org_id, user_id, role)
		VALUES ($1, $2, 'admin')
	`
	_, err = tx.Exec(ctx, orgUserQuery, org.ID, usr.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to link user to organization: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	// Notify superadmins of the new self-service trial signup (TRA-967).
	// Fire-and-forget on a detached context so it never delays or fails the
	// signup response; only this self-service path creates a trial org, so
	// invitation-based signup and internal org creation do not reach here.
	go s.notifyTrialSignup(context.Background(), org, usr.Email)

	accessToken, refreshToken, expiresIn, err := s.MintTokenPair(ctx, usr.ID, usr.Email, &org.ID, userAgent, ip, storage.SessionProof{PasswordHash: usr.PasswordHash}, generateJWT)
	if err != nil {
		return nil, err
	}

	return &auth.AuthResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    expiresIn,
		User:         usr,
	}, nil
}

// notifyTrialSignup emails every active superadmin that a new user self-service
// signed up and started a 1-month trial (TRA-967), so an operator can reach out
// and qualify the account. Best-effort: it is called fire-and-forget off the
// signup success path, a lookup failure is logged not propagated, and a send
// failure to one superadmin does not stop the others. Returns the number of
// superadmins successfully notified (used by tests).
func (s *Service) notifyTrialSignup(ctx context.Context, org organization.Organization, signupEmail string) int {
	if s.emailClient == nil {
		return 0
	}

	// Recipients default to every active superadmin, unless ORG_CREATE_NOTIFY_ADDR
	// overrides the fan-out with a single address (e.g. in preview, so e2e signup
	// churn notifies one operator instead of paging every superadmin).
	recipients := email.OrgNotifyOverride()
	if recipients == nil {
		admins, err := s.storage.ListSuperadmins(ctx)
		if err != nil {
			fmt.Printf("warning: failed to list superadmins for trial signup notification: %v\n", err)
			return 0
		}
		for _, admin := range admins {
			recipients = append(recipients, admin.Email)
		}
	}

	sent := 0
	for _, addr := range recipients {
		if err := s.emailClient.SendTrialSignupNotification(
			addr, org.Name, org.Identifier, signupEmail, org.SubscriptionExpiresAt,
		); err != nil {
			fmt.Printf("warning: failed to send trial signup notification to %s: %v\n", addr, err)
			continue
		}
		sent++
	}
	return sent
}

// signupWithInvitation handles signup when user has an invitation token
// Creates user WITHOUT personal org, adds to invited org atomically
func (s *Service) signupWithInvitation(ctx context.Context, request auth.SignupRequest, passwordHash, userAgent, ip string, generateJWT func(int, string, *int, time.Time) (string, error)) (*auth.AuthResponse, error) {
	// Hash the invitation token
	hash := sha256.Sum256([]byte(*request.InvitationToken))
	tokenHash := hex.EncodeToString(hash[:])

	// Get invitation info
	info, err := s.storage.GetInvitationInfoByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, fmt.Errorf("failed to get invitation: %w", err)
	}
	if info == nil {
		return nil, fmt.Errorf("invalid_token")
	}

	// Validate invitation status
	if time.Now().After(info.ExpiresAt) {
		return nil, fmt.Errorf("expired")
	}
	if info.CancelledAt != nil {
		return nil, fmt.Errorf("cancelled")
	}
	if info.AcceptedAt != nil {
		return nil, fmt.Errorf("already_accepted")
	}

	// Verify email matches (case-insensitive)
	if !strings.EqualFold(request.Email, info.Email) {
		return nil, fmt.Errorf("email_mismatch:%s", info.Email)
	}

	// Start transaction
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Create user (NO personal org)
	var usr user.User
	userQuery := `
		INSERT INTO trakrf.users (email, name, password_hash)
		VALUES (lower($1), lower($2), $3)
		RETURNING id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at
	`
	err = tx.QueryRow(ctx, userQuery, request.Email, request.Email, passwordHash).Scan(
		&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
		&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint") {
			return nil, fmt.Errorf("email already exists")
		}
		return nil, fmt.Errorf("failed to create user: %w", err)
	}

	// Add user to invited org
	addOrgUserQuery := `
		INSERT INTO trakrf.org_users (org_id, user_id, role)
		VALUES ($1, $2, $3)
	`
	_, err = tx.Exec(ctx, addOrgUserQuery, info.OrgID, usr.ID, info.Role)
	if err != nil {
		return nil, fmt.Errorf("failed to add user to organization: %w", err)
	}

	// Mark invitation as accepted
	acceptQuery := `
		UPDATE trakrf.org_invitations
		SET accepted_at = NOW()
		WHERE token = $1 AND accepted_at IS NULL
		RETURNING cancelled_at IS NOT NULL
	`
	var cancelled bool
	err = tx.QueryRow(ctx, acceptQuery, tokenHash).Scan(&cancelled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("already_accepted")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to accept invitation: %w", err)
	}
	if cancelled { // since the check above
		return nil, fmt.Errorf("cancelled")
	}

	// Commit transaction
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	accessToken, refreshToken, expiresIn, err := s.MintTokenPair(ctx, usr.ID, usr.Email, &info.OrgID, userAgent, ip, storage.SessionProof{PasswordHash: usr.PasswordHash}, generateJWT)
	if err != nil {
		return nil, err
	}

	return &auth.AuthResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    expiresIn,
		User:         usr,
	}, nil
}

// Login authenticates a user and returns an access JWT + refresh token pair.
func (s *Service) Login(ctx context.Context, request auth.LoginRequest, userAgent, ip string, comparePassword func(string, string) error, generateJWT func(int, string, *int, time.Time) (string, error)) (*auth.AuthResponse, error) {
	usr, err := s.storage.GetUserByEmail(ctx, request.Email)
	if err != nil {
		return nil, fmt.Errorf("failed to lookup user: %w", err)
	}

	if usr == nil {
		return nil, fmt.Errorf("invalid email or password")
	}

	err = comparePassword(request.Password, usr.PasswordHash)
	if err != nil {
		return nil, fmt.Errorf("invalid email or password")
	}

	orgIDPtr, err := s.storage.GetUserPreferredOrgID(ctx, usr.ID)
	if err != nil {
		// Log but don't fail login - user can still select org manually
		fmt.Printf("Warning: failed to get preferred org: %v\n", err)
	}

	var orgID int
	if orgIDPtr != nil {
		orgID = *orgIDPtr
	}

	// Persist last_login_at on the user row and reflect it in the response.
	// The in-memory usr was fetched before this point, so we must assign the
	// returned value — otherwise the login response serializes a stale null.
	var loginAt *time.Time
	err = s.db.QueryRow(ctx,
		`UPDATE trakrf.users SET last_login_at = NOW() WHERE id = $1 RETURNING last_login_at`,
		usr.ID,
	).Scan(&loginAt)
	if err != nil {
		return nil, fmt.Errorf("failed to record last_login_at: %w", err)
	}
	usr.LastLoginAt = loginAt

	// Per-org last_login_at is best-effort for admin views; log and continue on failure.
	if orgID != 0 {
		updateOrgLoginQuery := `
			UPDATE trakrf.org_users
			SET last_login_at = NOW()
			WHERE user_id = $1 AND org_id = $2 AND deleted_at IS NULL
		`
		_, err = s.db.Exec(ctx, updateOrgLoginQuery, usr.ID, orgID)
		if err != nil {
			fmt.Printf("Warning: failed to update org_users.last_login_at: %v\n", err)
		}
	}

	accessToken, refreshToken, expiresIn, err := s.MintTokenPair(ctx, usr.ID, usr.Email, orgIDPtr, userAgent, ip, storage.SessionProof{PasswordHash: usr.PasswordHash}, generateJWT)
	if errors.Is(err, storage.ErrStaleCredential) {
		return nil, fmt.Errorf("invalid email or password")
	}
	if err != nil {
		return nil, err
	}

	return &auth.AuthResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    expiresIn,
		User:         *usr,
	}, nil
}

// ForgotPassword initiates a password reset flow by sending an email with a reset token.
// Always returns nil to avoid leaking whether an email exists in the system.
func (s *Service) ForgotPassword(ctx context.Context, emailAddr, resetURL string) error {
	// Look up user by email
	usr, err := s.storage.GetUserByEmail(ctx, emailAddr)
	if err != nil {
		// Log error but don't return it to avoid leaking info
		fmt.Printf("Warning: failed to lookup user for password reset: %v\n", err)
		return nil
	}

	// If user not found, return success anyway (don't leak account existence)
	if usr == nil {
		return nil
	}

	// Delete any existing tokens for this user
	if err := s.storage.DeleteUserPasswordResetTokens(ctx, usr.ID); err != nil {
		fmt.Printf("Warning: failed to delete existing tokens: %v\n", err)
		// Continue anyway
	}

	// Generate 64-char hex token
	token, err := generateResetToken()
	if err != nil {
		fmt.Printf("Warning: failed to generate reset token: %v\n", err)
		return nil
	}

	// Store token with 72h expiry.
	//
	// TRA-1135 / TRA-1164: this was 24h, and a corporate mail gateway that
	// quarantines and later releases our messages (MCPSS runs Cisco IronPort)
	// routinely delivered the link after it had already died. Nothing in our
	// logs recorded that: the send succeeded and the token simply aged out, so
	// the user clicked a dead link and we saw nothing. 72h survives a slow
	// gateway and is still well short of the invitation flow's 7 days
	// (services/orgs/invitations.go), which has never had this problem.
	expiresAt := time.Now().Add(72 * time.Hour)
	if err := s.storage.CreatePasswordResetToken(ctx, usr.ID, usr.Email, token, expiresAt); err != nil {
		fmt.Printf("Warning: failed to store reset token: %v\n", err)
		return nil
	}

	// Send email via Resend
	if s.emailClient != nil {
		if err := s.emailClient.SendPasswordResetEmail(emailAddr, resetURL, token); err != nil {
			fmt.Printf("Warning: failed to send password reset email: %v\n", err)
			// Token is stored, but email failed - user can try again
		}
	}

	return nil
}

// ResetPassword validates a token and updates the user's password.
func (s *Service) ResetPassword(ctx context.Context, token, newPassword string, comparePassword func(string, string) error, hashPassword func(string) (string, error)) error {
	// Look up token
	resetToken, err := s.storage.GetPasswordResetToken(ctx, token)
	if err != nil {
		return fmt.Errorf("failed to lookup token: %w", err)
	}

	// Check if token exists and is not expired (already checked by query, but be explicit)
	if resetToken == nil {
		return fmt.Errorf("invalid or expired reset link")
	}

	usr, err := s.storage.GetUserByID(ctx, resetToken.UserID)
	if err != nil {
		return fmt.Errorf("failed to lookup user: %w", err)
	}
	if usr == nil {
		return fmt.Errorf("invalid or expired reset link")
	}
	// The link stays valid, so the user can pick another password.
	if comparePassword(newPassword, usr.PasswordHash) == nil {
		return ErrPasswordUnchanged
	}

	// Hash new password
	passwordHash, err := hashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("failed to hash password: %w", err)
	}

	err = s.storage.ResetUserPassword(ctx, resetToken.UserID, token, passwordHash)
	if errors.Is(err, storage.ErrResetTokenInvalid) {
		return fmt.Errorf("invalid or expired reset link")
	}
	if err != nil {
		return fmt.Errorf("failed to update password: %w", err)
	}

	return nil
}

// generateResetToken creates a cryptographically secure 64-character hex token.
func generateResetToken() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// slugifyOrgName converts organization name or email to URL-safe slug for identifier field.
// For emails, the entire email is slugified to guarantee uniqueness.
// Examples:
//
//	"My Company"           -> "my-company"
//	"mike@example.com"     -> "mike-example-com"
//	"alice.smith@acme.io"  -> "alice-smith-acme-io"
func slugifyOrgName(name string) string {
	slug := strings.ToLower(name)
	// Replace @ and . with hyphens (for email addresses)
	slug = strings.ReplaceAll(slug, "@", "-")
	slug = strings.ReplaceAll(slug, ".", "-")
	// Replace any other non-alphanumeric characters with hyphens
	reg := regexp.MustCompile(`[^a-z0-9-]+`)
	slug = reg.ReplaceAllString(slug, "-")
	// Trim leading/trailing hyphens
	slug = strings.Trim(slug, "-")
	return slug
}

// GetInvitationInfo returns invitation details for unauthenticated users
func (s *Service) GetInvitationInfo(ctx context.Context, token string) (*auth.InvitationInfoResponse, error) {
	// Hash the incoming token
	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	// Look up invitation by token hash
	info, err := s.storage.GetInvitationInfoByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, fmt.Errorf("failed to get invitation info: %w", err)
	}
	if info == nil {
		return nil, fmt.Errorf("invalid_token")
	}

	// Check if expired
	if time.Now().After(info.ExpiresAt) {
		return nil, fmt.Errorf("expired")
	}

	// Check if cancelled
	if info.CancelledAt != nil {
		return nil, fmt.Errorf("cancelled")
	}

	// Check if already accepted
	if info.AcceptedAt != nil {
		return nil, fmt.Errorf("already_accepted")
	}

	// Check if user already exists
	userExists, err := s.storage.UserExistsByEmail(ctx, info.Email)
	if err != nil {
		return nil, fmt.Errorf("failed to check user existence: %w", err)
	}

	return &auth.InvitationInfoResponse{
		OrgName:       info.OrgName,
		OrgIdentifier: info.OrgIdentifier,
		Role:          info.Role,
		Email:         info.Email,
		UserExists:    userExists,
		InviterName:   info.InviterName,
	}, nil
}

// AcceptInvitation validates token and adds user to org
func (s *Service) AcceptInvitation(ctx context.Context, token string, userID int) (*organization.AcceptInvitationResponse, error) {
	// Hash the incoming token
	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])

	// Look up invitation by token hash
	inv, err := s.storage.GetInvitationByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, fmt.Errorf("failed to get invitation: %w", err)
	}
	if inv == nil {
		return nil, fmt.Errorf("invalid_token")
	}

	// Verify accepting user's email matches invitation
	usr, err := s.storage.GetUserByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get user: %w", err)
	}
	if !strings.EqualFold(usr.Email, inv.Email) {
		return nil, fmt.Errorf("email_mismatch:%s", inv.Email)
	}

	// Check if expired
	if time.Now().After(inv.ExpiresAt) {
		return nil, fmt.Errorf("expired")
	}

	// Check if cancelled
	if inv.CancelledAt != nil {
		return nil, fmt.Errorf("cancelled")
	}

	// Check if already accepted
	if inv.AcceptedAt != nil {
		return nil, fmt.Errorf("already_accepted")
	}

	// Check if user is already a member
	isMember, err := s.storage.IsUserMemberOfOrg(ctx, userID, inv.OrgID)
	if err != nil {
		return nil, fmt.Errorf("failed to check membership: %w", err)
	}
	if isMember {
		return nil, fmt.Errorf("already_member")
	}

	// Accept invitation (atomic: mark accepted + add to org)
	err = s.storage.AcceptInvitation(ctx, inv.ID, userID, inv.OrgID, inv.Role)
	if err != nil {
		if strings.Contains(err.Error(), "already a member") {
			return nil, fmt.Errorf("already_member")
		}
		if strings.Contains(err.Error(), "already accepted") {
			return nil, fmt.Errorf("already_accepted")
		}
		if errors.Is(err, storage.ErrInvitationCancelled) {
			return nil, fmt.Errorf("cancelled")
		}
		return nil, fmt.Errorf("failed to accept invitation: %w", err)
	}

	// Get org name for response
	org, err := s.storage.GetOrganizationByID(ctx, inv.OrgID)
	if err != nil {
		return nil, fmt.Errorf("failed to get organization: %w", err)
	}

	return &organization.AcceptInvitationResponse{
		Message: fmt.Sprintf("You have joined %s", org.Name),
		OrgID:   inv.OrgID,
		OrgName: org.Name,
		Role:    inv.Role,
	}, nil
}
