package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
)

// PasswordResetToken represents a password reset token in the database
type PasswordResetToken struct {
	ID        int       `json:"id"`
	UserID    int       `json:"user_id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// CreatePasswordResetToken stores a new password reset token for a link sent to
// email. It fails if that is no longer the user's address. The lock makes a
// concurrent email change either wait and delete this token, or be seen here.
func (s *Storage) CreatePasswordResetToken(ctx context.Context, userID int, email, token string, expiresAt time.Time) error {
	query := `
		INSERT INTO trakrf.password_reset_tokens (user_id, token, expires_at)
		SELECT u.id, $2::text, $3::timestamptz
		FROM trakrf.users u
		WHERE u.id = $1 AND u.email = $4 AND u.deleted_at IS NULL
		FOR SHARE OF u
	`

	result, err := s.pool.Exec(ctx, query, userID, token, expiresAt, email)
	if err != nil {
		return fmt.Errorf("failed to create password reset token: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("failed to create password reset token: the user's email address changed")
	}

	return nil
}

// GetPasswordResetToken retrieves a token by its value, returns nil if not found or expired
func (s *Storage) GetPasswordResetToken(ctx context.Context, token string) (*PasswordResetToken, error) {
	query := `
		SELECT id, user_id, token, expires_at, created_at
		FROM trakrf.password_reset_tokens
		WHERE token = $1 AND expires_at > NOW()
	`

	var t PasswordResetToken
	err := s.pool.QueryRow(ctx, query, token).Scan(
		&t.ID, &t.UserID, &t.Token, &t.ExpiresAt, &t.CreatedAt,
	)

	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get password reset token: %w", err)
	}

	return &t, nil
}

// DeleteUserPasswordResetTokens removes all tokens for a user (used before creating a new one)
func (s *Storage) DeleteUserPasswordResetTokens(ctx context.Context, userID int) error {
	query := `DELETE FROM trakrf.password_reset_tokens WHERE user_id = $1`

	_, err := s.pool.Exec(ctx, query, userID)
	if err != nil {
		return fmt.Errorf("failed to delete user password reset tokens: %w", err)
	}

	return nil
}

// ErrResetTokenInvalid is returned when a reset token expired or was already
// used, or the user is gone.
var ErrResetTokenInvalid = errors.New("reset token is invalid or expired")

// ResetUserPassword spends a reset token to set a new password.
func (s *Storage) ResetUserPassword(ctx context.Context, userID int, token, passwordHash string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin password reset tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := lockUserPassword(ctx, tx, userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetTokenInvalid
		}
		return err
	}

	result, err := tx.Exec(ctx, `
		DELETE FROM trakrf.password_reset_tokens
		WHERE user_id = $1 AND token = $2 AND expires_at > NOW()
	`, userID, token)
	if err != nil {
		return fmt.Errorf("spend reset token: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrResetTokenInvalid
	}

	if _, err := updateUserPassword(ctx, tx, userID, passwordHash); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit password reset tx: %w", err)
	}
	return nil
}

// ChangeUserPassword replaces currentHash, the hash the caller's current
// password was checked against, and stores the refresh token for the caller's
// new session in the same transaction. It returns ErrStaleCredential when
// currentHash is no longer the stored one.
//
// issueAccessToken gets the new password change time. It runs before the commit,
// so its failure changes nothing, and while the row is locked, so a later
// password change is newer than the token.
func (s *Storage) ChangeUserPassword(ctx context.Context, userID int, currentHash, passwordHash string, orgID *int, refreshHash string, expiresAt time.Time, userAgent, ipStr string, issueAccessToken func(changedAt time.Time) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin password change tx: %w", err)
	}
	defer tx.Rollback(ctx)

	stored, err := lockUserPassword(ctx, tx, userID)
	if err != nil {
		return err
	}
	if stored != currentHash {
		return ErrStaleCredential
	}

	// The new session's insert below locks the org. Lock it before the session
	// rows, as deleting an org does, or the two can deadlock.
	if orgID != nil {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM trakrf.organizations WHERE id = $1 FOR KEY SHARE`, *orgID); err != nil {
			return fmt.Errorf("lock org for password change: %w", err)
		}
	}

	changedAt, err := updateUserPassword(ctx, tx, userID, passwordHash)
	if err != nil {
		return err
	}
	if err := issueAccessToken(changedAt); err != nil {
		return fmt.Errorf("issue access token: %w", err)
	}

	var ua, ip any
	if userAgent != "" {
		ua = userAgent
	}
	if parsed := net.ParseIP(ipStr); parsed != nil {
		ip = parsed.String()
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO trakrf.refresh_tokens (user_id, org_id, token_hash, expires_at, user_agent, ip)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, userID, orgID, refreshHash, expiresAt, ua, ip)
	if err != nil {
		return fmt.Errorf("insert refresh token after password change: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit password change tx: %w", err)
	}
	return nil
}

// lockUserPassword locks the user row and returns the stored password hash.
func lockUserPassword(ctx context.Context, tx pgx.Tx, userID int) (string, error) {
	var hash string
	err := tx.QueryRow(ctx, `
		SELECT password_hash FROM trakrf.users
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, userID).Scan(&hash)
	if err != nil {
		return "", fmt.Errorf("lock user for password write: %w", err)
	}
	return hash, nil
}

// updateUserPassword stores a new password hash, revokes every refresh token the
// user holds and deletes their reset links. It returns the change time. The
// caller must hold the row lock from lockUserPassword.
//
// It also clears must_change_password (TRA-1135). This is the single funnel
// both routes to a new password write through — the authenticated change
// (TRA-1130) and the emailed reset token — so putting the clear here is what
// makes "the flag comes off when the user picks their own password" true of
// both without either caller knowing the flag exists. The revocation is here for
// the same reason.
func updateUserPassword(ctx context.Context, tx pgx.Tx, userID int, passwordHash string) (time.Time, error) {
	// The app's clock, because that is what stamps the session tokens this is
	// compared with. Read under the lock, so every token already issued is older.
	// It never moves back: after a fast clock is corrected, tokens stamped with the
	// earlier, later-looking change would otherwise count as newer than this one.
	var changedAt time.Time
	err := tx.QueryRow(ctx, `
		UPDATE trakrf.users
		SET password_hash = $2, password_changed_at = GREATEST($3, password_changed_at + INTERVAL '1 microsecond'), must_change_password = FALSE, updated_at = NOW()
		WHERE id = $1
		RETURNING password_changed_at
	`, userID, passwordHash, time.Now()).Scan(&changedAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to update user password: %w", err)
	}

	_, err = tx.Exec(ctx, `
		UPDATE trakrf.refresh_tokens SET revoked_at = NOW()
		WHERE user_id = $1 AND revoked_at IS NULL
	`, userID)
	if err != nil {
		return time.Time{}, fmt.Errorf("revoke refresh tokens after password change: %w", err)
	}

	_, err = tx.Exec(ctx, `DELETE FROM trakrf.password_reset_tokens WHERE user_id = $1`, userID)
	if err != nil {
		return time.Time{}, fmt.Errorf("delete reset tokens after password change: %w", err)
	}
	return changedAt, nil
}
