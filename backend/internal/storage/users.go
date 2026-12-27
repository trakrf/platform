package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/user"
)

// ListUsers retrieves a paginated list of active users ordered by creation date.
func (s *Storage) ListUsers(ctx context.Context, limit, offset int) ([]user.User, int, error) {
	query := `
		SELECT id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at,
		       is_superadmin, last_org_id, must_change_password
		FROM trakrf.users
		WHERE deleted_at IS NULL
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`

	rows, err := s.pool.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query users: %w", err)
	}
	defer rows.Close()

	users := []user.User{}
	for rows.Next() {
		var usr user.User
		err := rows.Scan(&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
			&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt,
			&usr.IsSuperadmin, &usr.LastOrgID, &usr.MustChangePassword)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan user: %w", err)
		}
		users = append(users, usr)
	}

	var total int
	err = s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM trakrf.users WHERE deleted_at IS NULL").Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count users: %w", err)
	}

	return users, total, nil
}

// ListSuperadmins retrieves all active (non-deleted) superadmin users across
// all orgs, ordered by email. Used for system-wide operator notifications
// (e.g. self-service trial signup alerts, TRA-967). The users table is not
// RLS-gated, so this returns every superadmin regardless of org context.
func (s *Storage) ListSuperadmins(ctx context.Context) ([]user.User, error) {
	query := `
		SELECT id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at,
		       is_superadmin, last_org_id, must_change_password
		FROM trakrf.users
		WHERE is_superadmin = true AND deleted_at IS NULL
		ORDER BY email ASC
	`

	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to query superadmins: %w", err)
	}
	defer rows.Close()

	admins := []user.User{}
	for rows.Next() {
		var usr user.User
		err := rows.Scan(&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
			&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt,
			&usr.IsSuperadmin, &usr.LastOrgID, &usr.MustChangePassword)
		if err != nil {
			return nil, fmt.Errorf("failed to scan superadmin: %w", err)
		}
		admins = append(admins, usr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate superadmins: %w", err)
	}

	return admins, nil
}

// GetUserByID retrieves a single user by their ID.
func (s *Storage) GetUserByID(ctx context.Context, id int) (*user.User, error) {
	query := `
		SELECT id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at,
		       is_superadmin, last_org_id, must_change_password
		FROM trakrf.users
		WHERE id = $1 AND deleted_at IS NULL
	`

	var usr user.User
	err := s.pool.QueryRow(ctx, query, id).Scan(
		&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
		&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt,
		&usr.IsSuperadmin, &usr.LastOrgID, &usr.MustChangePassword)

	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get user: %w", err)
	}

	return &usr, nil
}

// GetUserByEmail retrieves a single user by their email address.
func (s *Storage) GetUserByEmail(ctx context.Context, email string) (*user.User, error) {
	query := `
		SELECT id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at,
		       is_superadmin, last_org_id, must_change_password
		FROM trakrf.users
		WHERE email = lower($1) AND deleted_at IS NULL
	`

	var usr user.User
	err := s.pool.QueryRow(ctx, query, email).Scan(
		&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
		&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt,
		&usr.IsSuperadmin, &usr.LastOrgID, &usr.MustChangePassword)

	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get user by email: %w", err)
	}

	return &usr, nil
}

// CreateUser is gone with POST /api/v1/users (TRA-1103). Its only production
// caller was that handler; user creation lives in the auth service's signup and
// invitation-accept paths, which hash the password properly and write the
// org_users row that makes the account usable.

// UpdateUser updates a user with the provided partial fields.
func (s *Storage) UpdateUser(ctx context.Context, id int, request user.UpdateUserRequest) (*user.User, error) {
	return s.updateUser(ctx, id, request, nil)
}

// UpdateOwnUser is UpdateUser for a user editing their own account with an
// access token issued at tokenIssuedAt. It changes nothing and returns nil when
// the password changed after that.
func (s *Storage) UpdateOwnUser(ctx context.Context, id int, request user.UpdateUserRequest, tokenIssuedAt time.Time) (*user.User, error) {
	return s.updateUser(ctx, id, request, &tokenIssuedAt)
}

func (s *Storage) updateUser(ctx context.Context, id int, request user.UpdateUserRequest, tokenIssuedAt *time.Time) (*user.User, error) {
	updates := []string{}
	args := []any{id}
	argPos := 2

	if request.Name != nil {
		updates = append(updates, fmt.Sprintf("name = $%d", argPos))
		args = append(args, *request.Name)
		argPos++
	}
	if request.Email != nil {
		updates = append(updates, fmt.Sprintf("email = lower($%d)", argPos))
		args = append(args, *request.Email)
		argPos++
	}
	// TRA-1135: the superadmin forced-rotation toggle. Nil means "not
	// mentioned", not "false" — renaming a flagged user must not let them
	// back into the app.
	if request.MustChangePassword != nil {
		updates = append(updates, fmt.Sprintf("must_change_password = $%d", argPos))
		args = append(args, *request.MustChangePassword)
		argPos++
	}

	if len(updates) == 0 {
		return s.GetUserByID(ctx, id)
	}

	args = append(args, tokenIssuedAt)
	query := fmt.Sprintf(`
		UPDATE trakrf.users
		SET %s, updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL
		  AND ($%d::timestamptz IS NULL OR password_changed_at IS NULL OR password_changed_at <= $%[2]d)
		RETURNING id, email, name, password_hash, last_login_at, settings, metadata, created_at, updated_at,
		          is_superadmin, last_org_id, must_change_password
	`, strings.Join(updates, ", "), argPos)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin user update tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var usr user.User
	err = tx.QueryRow(ctx, query, args...).Scan(
		&usr.ID, &usr.Email, &usr.Name, &usr.PasswordHash, &usr.LastLoginAt,
		&usr.Settings, &usr.Metadata, &usr.CreatedAt, &usr.UpdatedAt,
		&usr.IsSuperadmin, &usr.LastOrgID, &usr.MustChangePassword)

	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		// Same mapping CreateUser does above: a colliding email is a 409 for
		// the caller, not a 500. Without it the handlers' duplicate-email
		// branch is unreachable (TRA-958).
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "unique constraint") {
			return nil, errors.ErrUserDuplicateEmail
		}
		return nil, fmt.Errorf("failed to update user: %w", err)
	}

	// Reset links went to the old address. A separate statement, so it sees a link
	// that was committed while the update waited for the row.
	if request.Email != nil {
		if _, err := tx.Exec(ctx, `DELETE FROM trakrf.password_reset_tokens WHERE user_id = $1`, id); err != nil {
			return nil, fmt.Errorf("delete reset tokens after email change: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit user update tx: %w", err)
	}

	return &usr, nil
}

// IsSessionStale reports whether a session token issued at issuedAt has been
// overtaken: the user's password changed since, or the user is gone.
func (s *Storage) IsSessionStale(ctx context.Context, userID int, issuedAt time.Time) (bool, error) {
	var stale bool
	err := s.pool.QueryRow(ctx, `
		SELECT NOT EXISTS (
			SELECT 1 FROM trakrf.users
			WHERE id = $1 AND deleted_at IS NULL
			  AND (password_changed_at IS NULL OR password_changed_at <= $2)
		)
	`, userID, issuedAt).Scan(&stale)
	if err != nil {
		return false, fmt.Errorf("check session: %w", err)
	}
	return stale, nil
}

// SoftDeleteUser marks a user as deleted by setting deleted_at timestamp.
func (s *Storage) SoftDeleteUser(ctx context.Context, id int) error {
	query := `UPDATE trakrf.users SET deleted_at = NOW() WHERE id = $1 AND deleted_at IS NULL`
	result, err := s.pool.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("failed to delete user: %w", err)
	}

	if result.RowsAffected() == 0 {
		return errors.ErrUserNotFound
	}

	return nil
}

// UserExistsByEmail checks if a user exists with the given email (case-insensitive)
func (s *Storage) UserExistsByEmail(ctx context.Context, email string) (bool, error) {
	query := `SELECT EXISTS(SELECT 1 FROM trakrf.users WHERE LOWER(email) = LOWER($1) AND deleted_at IS NULL)`
	var exists bool
	err := s.pool.QueryRow(ctx, query, email).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("failed to check user exists by email: %w", err)
	}
	return exists, nil
}

// UpdateUserLastOrg sets the user's last_org_id for org switching.
func (s *Storage) UpdateUserLastOrg(ctx context.Context, userID, orgID int) error {
	query := `UPDATE trakrf.users SET last_org_id = $2, updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`
	result, err := s.pool.Exec(ctx, query, userID, orgID)
	if err != nil {
		return fmt.Errorf("failed to update last org: %w", err)
	}
	if result.RowsAffected() == 0 {
		return errors.ErrUserNotFound
	}
	return nil
}

// GetUserPreferredOrgID returns the user's last_org_id if set and valid,
// otherwise returns their first org membership (by name), or nil if no orgs.
func (s *Storage) GetUserPreferredOrgID(ctx context.Context, userID int) (*int, error) {
	query := `
		SELECT COALESCE(
			-- First try: user's last_org_id if they're still a member
			(SELECT u.last_org_id
			 FROM trakrf.users u
			 JOIN trakrf.org_users ou ON ou.org_id = u.last_org_id AND ou.user_id = u.id
			 JOIN trakrf.organizations o ON o.id = u.last_org_id
			 WHERE u.id = $1 AND u.last_org_id IS NOT NULL
			   AND ou.deleted_at IS NULL AND u.deleted_at IS NULL AND o.deleted_at IS NULL),
			-- Fallback: first org by name (consistent with ListUserOrgs)
			(SELECT ou.org_id
			 FROM trakrf.org_users ou
			 JOIN trakrf.organizations o ON o.id = ou.org_id
			 WHERE ou.user_id = $1 AND ou.deleted_at IS NULL AND o.deleted_at IS NULL
			 ORDER BY o.name ASC
			 LIMIT 1)
		) as org_id
	`
	var orgID *int
	err := s.pool.QueryRow(ctx, query, userID).Scan(&orgID)
	if err == pgx.ErrNoRows || orgID == nil {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get user preferred org: %w", err)
	}
	return orgID, nil
}
