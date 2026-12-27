package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	authmodels "github.com/trakrf/platform/backend/internal/models/auth"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// ErrInvalidCurrentPassword is returned by ChangePassword when the supplied
// current password does not match the stored hash. The handler maps it to a
// 400 rather than a 401 — the caller is authenticated, just wrong about the
// password.
var ErrInvalidCurrentPassword = errors.New("invalid_current_password")

// ErrPasswordUnchanged is returned by ChangePassword and ResetPassword when the
// new password is the current one. Accepting it would clear must_change_password and leave the
// account on the password that flag exists to retire.
var ErrPasswordUnchanged = errors.New("password_unchanged")

// ChangePassword verifies the user's current password and replaces the stored
// hash with one of the new password (TRA-1130). Hash/compare functions are
// injected the same way Signup/Login take them.
//
// Storing the password revokes every session, so the caller gets a new token
// pair to carry on with. It is scoped to orgID while the user may still use that
// org, and otherwise to the org a login would pick.
func (s *Service) ChangePassword(ctx context.Context, userID int, orgID *int, request authmodels.ChangePasswordRequest, userAgent, ip string, comparePassword func(string, string) error, hashPassword func(string) (string, error), generateJWT func(int, string, *int, time.Time) (string, error)) (*authmodels.ChangePasswordResponse, error) {
	usr, err := s.storage.GetUserByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to lookup user: %w", err)
	}
	if usr == nil {
		return nil, fmt.Errorf("user not found")
	}

	if err := comparePassword(request.CurrentPassword, usr.PasswordHash); err != nil {
		return nil, ErrInvalidCurrentPassword
	}
	if request.NewPassword == request.CurrentPassword {
		return nil, ErrPasswordUnchanged
	}

	allowed, err := s.mayUseOrg(ctx, usr, orgID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		orgID, err = s.storage.GetUserPreferredOrgID(ctx, usr.ID)
		if err != nil {
			return nil, err
		}
	}

	passwordHash, err := hashPassword(request.NewPassword)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}

	refreshToken, err := generateRefreshSecret()
	if err != nil {
		return nil, err
	}

	var accessToken string
	issueAccessToken := func(changedAt time.Time) (err error) {
		accessToken, err = generateJWT(usr.ID, usr.Email, orgID, changedAt)
		return err
	}
	err = s.storage.ChangeUserPassword(ctx, usr.ID, usr.PasswordHash, passwordHash, orgID,
		hashRefreshSecret(refreshToken), time.Now().Add(refreshTokenTTL), userAgent, ip, issueAccessToken)
	if errors.Is(err, storage.ErrStaleCredential) {
		return nil, ErrInvalidCurrentPassword
	}
	if err != nil {
		return nil, fmt.Errorf("failed to update password: %w", err)
	}

	return &authmodels.ChangePasswordResponse{
		Message:      "Password updated successfully",
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    jwt.GetExpirationSeconds(),
	}, nil
}
