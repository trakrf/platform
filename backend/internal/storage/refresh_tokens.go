package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
)

// RefreshToken represents a row in trakrf.refresh_tokens.
type RefreshToken struct {
	ID         int64
	TokenType  string
	UserID     *int
	OrgID      *int
	APIKeyID   *int64
	TokenHash  string
	UserAgent  *string
	IP         *net.IP
	CreatedAt  time.Time
	ExpiresAt  time.Time
	UsedAt     *time.Time
	ReplacedBy *int64
	RevokedAt  *time.Time
}

// ErrStaleCredential is returned when a password change overtook the password or
// token the caller authenticated with.
var ErrStaleCredential = errors.New("credential predates a password change")

// SessionProof is what the caller authenticated with. One field is enough. The
// zero value only passes for a user who has never changed their password.
type SessionProof struct {
	PasswordHash string    // the stored hash a password was checked against
	IssuedAt     time.Time // when the access token presented was issued
}

// PasswordChangedAt returns when the user's password last changed, or the zero
// time if it never has.
func (s *Storage) PasswordChangedAt(ctx context.Context, userID int) (time.Time, error) {
	var changedAt *time.Time
	err := s.pool.QueryRow(ctx, `SELECT password_changed_at FROM trakrf.users WHERE id = $1`, userID).Scan(&changedAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("get password change time: %w", err)
	}
	if changedAt == nil {
		return time.Time{}, nil
	}
	return *changedAt, nil
}

// CreateRefreshToken inserts a new refresh-token row and returns its ID. It
// returns ErrStaleCredential when the password changed after proof was obtained.
func (s *Storage) CreateRefreshToken(ctx context.Context, userID int, orgID *int, tokenHash string, expiresAt time.Time, userAgent, ipStr string, proof SessionProof) (int64, error) {
	var ua, ip any
	if userAgent != "" {
		ua = userAgent
	}
	if parsed := net.ParseIP(ipStr); parsed != nil {
		ip = parsed.String()
	}

	// FOR SHARE waits out a concurrent password change, then rechecks the WHERE
	// against the new row. Without it the revocation could miss this insert.
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO trakrf.refresh_tokens (user_id, org_id, token_hash, expires_at, user_agent, ip)
		SELECT u.id, $2::bigint, $3::text, $4::timestamptz, $5::text, $6::inet
		FROM trakrf.users u
		WHERE u.id = $1 AND u.deleted_at IS NULL
		  AND (u.password_hash = $7 OR u.password_changed_at IS NULL OR u.password_changed_at <= $8)
		FOR SHARE OF u
		RETURNING id
	`, userID, orgID, tokenHash, expiresAt, ua, ip, proof.PasswordHash, proof.IssuedAt).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrStaleCredential
	}
	if err != nil {
		return 0, fmt.Errorf("failed to create refresh token: %w", err)
	}
	return id, nil
}

// GetRefreshTokenByHash returns the row for a given hash, or (nil, nil) if absent.
func (s *Storage) GetRefreshTokenByHash(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	var t RefreshToken
	var ipStr *string
	err := s.pool.QueryRow(ctx, `
		SELECT id, token_type, user_id, org_id, api_key_id, token_hash, user_agent, host(ip), created_at, expires_at, used_at, replaced_by, revoked_at
		FROM trakrf.refresh_tokens
		WHERE token_hash = $1
	`, tokenHash).Scan(
		&t.ID, &t.TokenType, &t.UserID, &t.OrgID, &t.APIKeyID, &t.TokenHash, &t.UserAgent, &ipStr,
		&t.CreatedAt, &t.ExpiresAt, &t.UsedAt, &t.ReplacedBy, &t.RevokedAt,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get refresh token: %w", err)
	}
	if ipStr != nil {
		parsed := net.ParseIP(*ipStr)
		if parsed != nil {
			t.IP = &parsed
		}
	}
	return &t, nil
}

// RotateRefreshToken atomically marks the old token used and inserts the new one,
// linking old.replaced_by → new.id. Returns the new row's ID, or ErrStaleCredential
// if the old token has been revoked since the caller read it.
func (s *Storage) RotateRefreshToken(ctx context.Context, oldID int64, userID int, orgID *int, newHash string, expiresAt time.Time, userAgent, ipStr string) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin rotate tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Wait out a concurrent password change: its revocation cannot see a row
	// this transaction has inserted but not committed.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM trakrf.users WHERE id = $1 FOR SHARE`, userID); err != nil {
		return 0, fmt.Errorf("lock user for rotate: %w", err)
	}

	var ua, ip any
	if userAgent != "" {
		ua = userAgent
	}
	if parsed := net.ParseIP(ipStr); parsed != nil {
		ip = parsed.String()
	}

	var newID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO trakrf.refresh_tokens (user_id, org_id, token_hash, expires_at, user_agent, ip)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`, userID, orgID, newHash, expiresAt, ua, ip).Scan(&newID)
	if err != nil {
		return 0, fmt.Errorf("insert new refresh row: %w", err)
	}

	result, err := tx.Exec(ctx, `
		UPDATE trakrf.refresh_tokens
		SET used_at = NOW(), replaced_by = $2
		WHERE id = $1 AND revoked_at IS NULL
	`, oldID, newID)
	if err != nil {
		return 0, fmt.Errorf("mark old refresh row used: %w", err)
	}
	if result.RowsAffected() == 0 {
		return 0, ErrStaleCredential
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit rotate tx: %w", err)
	}
	return newID, nil
}

// RevokeRefreshToken sets revoked_at on a single row.
func (s *Storage) RevokeRefreshToken(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE trakrf.refresh_tokens SET revoked_at = NOW()
		WHERE id = $1 AND revoked_at IS NULL
	`, id)
	if err != nil {
		return fmt.Errorf("revoke refresh token: %w", err)
	}
	return nil
}

// RevokeRefreshTokenChain walks the replaced_by lineage forward from startID and
// revokes every reachable row. Used on replay-detection: a presented used-token
// signals the chain is compromised.
func (s *Storage) RevokeRefreshTokenChain(ctx context.Context, startID int64) error {
	_, err := s.pool.Exec(ctx, `
		WITH RECURSIVE chain(id) AS (
			SELECT id FROM trakrf.refresh_tokens WHERE id = $1
			UNION ALL
			SELECT rt.replaced_by
			FROM trakrf.refresh_tokens rt
			JOIN chain c ON rt.id = c.id
			WHERE rt.replaced_by IS NOT NULL
		)
		UPDATE trakrf.refresh_tokens
		SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE id IN (SELECT id FROM chain WHERE id IS NOT NULL)
	`, startID)
	if err != nil {
		return fmt.Errorf("revoke refresh chain: %w", err)
	}
	return nil
}

// CreateAPIRefreshToken inserts a token_type='api' refresh row (user_id NULL,
// api_key_id set) and returns its ID. Mirrors CreateRefreshToken for the
// OAuth2 client_credentials grant (TRA-846).
func (s *Storage) CreateAPIRefreshToken(ctx context.Context, apiKeyID int64, orgID *int, tokenHash string, expiresAt time.Time, userAgent, ipStr string) (int64, error) {
	var ua, ip any
	if userAgent != "" {
		ua = userAgent
	}
	if parsed := net.ParseIP(ipStr); parsed != nil {
		ip = parsed.String()
	}

	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO trakrf.refresh_tokens (token_type, api_key_id, org_id, token_hash, expires_at, user_agent, ip)
		VALUES ('api', $1, $2, $3, $4, $5, $6)
		RETURNING id
	`, apiKeyID, orgID, tokenHash, expiresAt, ua, ip).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("failed to create api refresh token: %w", err)
	}
	return id, nil
}

// RotateAPIRefreshToken atomically marks the old api token used and inserts a
// new api row, linking old.replaced_by → new.id. Returns the new row's ID.
func (s *Storage) RotateAPIRefreshToken(ctx context.Context, oldID, apiKeyID int64, orgID *int, newHash string, expiresAt time.Time, userAgent, ipStr string) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin api rotate tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var ua, ip any
	if userAgent != "" {
		ua = userAgent
	}
	if parsed := net.ParseIP(ipStr); parsed != nil {
		ip = parsed.String()
	}

	var newID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO trakrf.refresh_tokens (token_type, api_key_id, org_id, token_hash, expires_at, user_agent, ip)
		VALUES ('api', $1, $2, $3, $4, $5, $6)
		RETURNING id
	`, apiKeyID, orgID, newHash, expiresAt, ua, ip).Scan(&newID)
	if err != nil {
		return 0, fmt.Errorf("insert new api refresh row: %w", err)
	}

	_, err = tx.Exec(ctx, `
		UPDATE trakrf.refresh_tokens
		SET used_at = NOW(), replaced_by = $2
		WHERE id = $1
	`, oldID, newID)
	if err != nil {
		return 0, fmt.Errorf("mark old api refresh row used: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit api rotate tx: %w", err)
	}
	return newID, nil
}
