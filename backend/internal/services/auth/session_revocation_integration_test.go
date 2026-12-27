//go:build integration
// +build integration

package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models"
	authmodels "github.com/trakrf/platform/backend/internal/models/auth"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/jwt"
	"github.com/trakrf/platform/backend/internal/util/password"
)

type sessionFixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *storage.Storage
	svc   *Service
}

func newSessionFixture(t *testing.T) *sessionFixture {
	t.Helper()
	t.Setenv("JWT_SECRET", "session-revocation-test")
	store, cleanup := testutil.SetupTestDB(t)
	t.Cleanup(cleanup)
	pool := store.Pool().(*pgxpool.Pool)
	return &sessionFixture{t: t, pool: pool, store: store, svc: NewService(pool, store, nil)}
}

func (f *sessionFixture) user(email string) int {
	f.t.Helper()
	hash, err := password.Hash("oldpass123")
	require.NoError(f.t, err)
	var id int
	require.NoError(f.t, f.pool.QueryRow(context.Background(), `
		INSERT INTO trakrf.users (name, email, password_hash) VALUES ($1, $1, $2) RETURNING id`,
		email, hash).Scan(&id))
	return id
}

func (f *sessionFixture) org(identifier string, members ...int) int {
	f.t.Helper()
	var id int
	require.NoError(f.t, f.pool.QueryRow(context.Background(), `
		INSERT INTO trakrf.organizations (name, identifier) VALUES ($1, $1) RETURNING id`,
		identifier).Scan(&id))
	for _, m := range members {
		require.NoError(f.t, f.store.AddUserToOrg(context.Background(), id, m, models.RoleAdmin))
	}
	return id
}

func (f *sessionFixture) session(userID int, orgID *int) string {
	f.t.Helper()
	_, secret, _, err := f.svc.MintTokenPair(context.Background(), userID, "session@example.com", orgID, "", "", storage.SessionProof{}, jwt.Generate)
	require.NoError(f.t, err)
	return secret
}

func (f *sessionFixture) refresh(secret string) error {
	_, err := f.svc.Refresh(context.Background(), secret, "", "", jwt.Generate)
	return err
}

func (f *sessionFixture) revoked(secret string) bool {
	f.t.Helper()
	row, err := f.store.GetRefreshTokenByHash(context.Background(), hashRefreshSecret(secret))
	require.NoError(f.t, err)
	require.NotNil(f.t, row)
	return row.RevokedAt != nil
}

func TestRemoveMemberRevokesOnlyThatOrgsSessions(t *testing.T) {
	f := newSessionFixture(t)
	removed, other := f.user("removed@example.com"), f.user("other@example.com")
	orgA, orgB := f.org("org-a", removed, other), f.org("org-b", removed)

	inA, inB, otherInA := f.session(removed, &orgA), f.session(removed, &orgB), f.session(other, &orgA)

	require.NoError(t, f.store.RemoveMember(context.Background(), orgA, removed))

	require.True(t, f.revoked(inA))
	require.Error(t, f.refresh(inA))
	require.NoError(t, f.refresh(inB), "another org's session must survive")
	require.NoError(t, f.refresh(otherInA), "another member's session must survive")
}

// The membership check on refresh stands on its own: a token minted after the
// removal was never there to revoke.
func TestRefreshChecksOrgMembership(t *testing.T) {
	f := newSessionFixture(t)
	outsider, admin, orgless := f.user("outsider@example.com"), f.user("super@example.com"), f.user("orgless@example.com")
	_, err := f.pool.Exec(context.Background(), `UPDATE trakrf.users SET is_superadmin = TRUE WHERE id = $1`, admin)
	require.NoError(t, err)
	org := f.org("org-a")

	require.EqualError(t, f.refresh(f.session(outsider, &org)), "invalid_refresh_token")
	require.NoError(t, f.refresh(f.session(admin, &org)), "a superadmin needs no membership")
	require.NoError(t, f.refresh(f.session(orgless, nil)), "a login with no org has nothing to check")
}

func TestResetPasswordRevokesSessions(t *testing.T) {
	f := newSessionFixture(t)
	user, other := f.user("reset@example.com"), f.user("other@example.com")
	org := f.org("org-a", user, other)
	first, second, bystander := f.session(user, &org), f.session(user, nil), f.session(other, &org)

	const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	require.NoError(t, f.store.CreatePasswordResetToken(context.Background(), user, "reset@example.com", token, time.Now().Add(time.Hour)))
	require.NoError(t, f.svc.ResetPassword(context.Background(), token, "newpass123", password.Compare, password.Hash))

	require.Error(t, f.refresh(first))
	require.Error(t, f.refresh(second))
	require.NoError(t, f.refresh(bystander))
}

func TestChangePasswordKeepsOnlyTheCallersSession(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("change@example.com")
	org := f.org("org-a", user)
	old := f.session(user, &org)

	change := func(current, next string) (*authmodels.ChangePasswordResponse, error) {
		return f.svc.ChangePassword(context.Background(), user, &org, authmodels.ChangePasswordRequest{
			CurrentPassword: current, NewPassword: next,
		}, "", "", password.Compare, password.Hash, jwt.Generate)
	}

	_, err := change("wrong-one1", "newpass123")
	require.ErrorIs(t, err, ErrInvalidCurrentPassword)
	require.False(t, f.revoked(old), "a refused change must sign nobody out")

	resp, err := change("oldpass123", "newpass123")
	require.NoError(t, err)
	require.Error(t, f.refresh(old))
	require.NoError(t, f.refresh(resp.RefreshToken), "the caller stays signed in")
	claims, err := jwt.Validate(resp.AccessToken)
	require.NoError(t, err)
	require.Equal(t, &org, claims.CurrentOrgID)
}

// The new token pair follows the same membership rule as a refresh.
func TestChangePasswordDoesNotRenewARemovedOrg(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("change-removed@example.com")
	org := f.org("org-a")

	resp, err := f.svc.ChangePassword(context.Background(), user, &org, authmodels.ChangePasswordRequest{
		CurrentPassword: "oldpass123", NewPassword: "newpass123",
	}, "", "", password.Compare, password.Hash, jwt.Generate)
	require.NoError(t, err)

	claims, err := jwt.Validate(resp.AccessToken)
	require.NoError(t, err)
	require.Nil(t, claims.CurrentOrgID)
}

// A refresh that read its token before the revocation must not slip a new
// token in after it.
func TestRotateRefusesARevokedToken(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("rotate@example.com")
	secret := f.session(user, nil)
	row, err := f.store.GetRefreshTokenByHash(context.Background(), hashRefreshSecret(secret))
	require.NoError(t, err)
	require.NoError(t, f.store.RevokeRefreshToken(context.Background(), row.ID))

	const newHash = "rotated-after-revocation"
	_, err = f.store.RotateRefreshToken(context.Background(), row.ID, user, nil, newHash, time.Now().Add(time.Hour), "", "")
	require.Error(t, err)
	leaked, err := f.store.GetRefreshTokenByHash(context.Background(), newHash)
	require.NoError(t, err)
	require.Nil(t, leaked, "the refused rotation must leave no new token")
}

func (f *sessionFixture) change(user int, org *int, current, next string) (*authmodels.ChangePasswordResponse, error) {
	return f.svc.ChangePassword(context.Background(), user, org, authmodels.ChangePasswordRequest{
		CurrentPassword: current, NewPassword: next,
	}, "", "", password.Compare, password.Hash, jwt.Generate)
}

// Switching org starts a new session from an access token alone, so a token from
// before the password change must not be enough.
func TestAccessTokenFromBeforeAPasswordChangeCannotStartASession(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("stale-access@example.com")
	org := f.org("org-a", user)

	switchOrg := func(accessToken string) error {
		claims, err := jwt.Validate(accessToken)
		require.NoError(t, err)
		_, _, _, err = f.svc.MintTokenPair(context.Background(), user, claims.Email, &org, "", "",
			storage.SessionProof{IssuedAt: claims.IssuedAtTime()}, jwt.Generate)
		return err
	}

	stolen, err := jwt.Generate(user, "stale-access@example.com", &org, time.Time{})
	require.NoError(t, err)
	require.NoError(t, switchOrg(stolen))

	resp, err := f.change(user, &org, "oldpass123", "newpass123")
	require.NoError(t, err)

	require.ErrorIs(t, switchOrg(stolen), storage.ErrStaleCredential)
	require.NoError(t, switchOrg(resp.AccessToken), "the caller's new token still switches org")
}

// A clock that ran ahead when the password changed must not lock the user out
// once it is corrected, and the correction must not revive an older token.
func TestSessionsRecoverFromAPasswordChangeStampedInTheFuture(t *testing.T) {
	f := newSessionFixture(t)
	ctx := context.Background()
	user := f.user("fast-clock@example.com")
	org := f.org("org-a", user)

	// Issued by the fast clock, shortly before the change.
	old, err := jwt.Generate(user, "fast-clock@example.com", &org, time.Now().Add(23*time.Hour))
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE trakrf.users SET password_changed_at = NOW() + INTERVAL '1 day' WHERE id = $1`, user)
	require.NoError(t, err)

	resp, err := f.svc.Login(ctx, authmodels.LoginRequest{
		Email: "fast-clock@example.com", Password: "oldpass123",
	}, "", "", password.Compare, jwt.Generate)
	require.NoError(t, err)

	switchOrg := func(accessToken string) error {
		claims, err := jwt.Validate(accessToken)
		require.NoError(t, err)
		_, _, _, err = f.svc.MintTokenPair(ctx, user, claims.Email, &org, "", "",
			storage.SessionProof{IssuedAt: claims.IssuedAtTime()}, jwt.Generate)
		return err
	}
	require.NoError(t, switchOrg(resp.AccessToken))
	require.ErrorIs(t, switchOrg(old), storage.ErrStaleCredential)

	refreshed, err := f.svc.Refresh(ctx, resp.RefreshToken, "", "", jwt.Generate)
	require.NoError(t, err)
	require.NoError(t, switchOrg(refreshed.AccessToken))

	// The next change ends those sessions, though it happens at an earlier time.
	changed, err := f.change(user, &org, "oldpass123", "newpass123")
	require.NoError(t, err)
	require.NoError(t, switchOrg(changed.AccessToken))
	for _, token := range []string{old, resp.AccessToken, refreshed.AccessToken} {
		require.ErrorIs(t, switchOrg(token), storage.ErrStaleCredential)
	}
}

// The password is changed while the login is still comparing the old one.
func TestLoginOvertakenByAPasswordChangeIsRefused(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("race-login@example.com")

	_, err := f.svc.Login(context.Background(), authmodels.LoginRequest{
		Email: "race-login@example.com", Password: "oldpass123",
	}, "", "", func(plain, hash string) error {
		_, changeErr := f.change(user, nil, "oldpass123", "newpass123")
		require.NoError(t, changeErr)
		return password.Compare(plain, hash)
	}, jwt.Generate)
	require.EqualError(t, err, "invalid email or password")
}

func TestPasswordChangeOvertakenByAnotherIsRefused(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("race-change@example.com")

	_, err := f.svc.ChangePassword(context.Background(), user, nil, authmodels.ChangePasswordRequest{
		CurrentPassword: "oldpass123", NewPassword: "loser12345",
	}, "", "", password.Compare, func(plain string) (string, error) {
		_, changeErr := f.change(user, nil, "oldpass123", "winner1234")
		require.NoError(t, changeErr)
		return password.Hash(plain)
	}, jwt.Generate)
	require.ErrorIs(t, err, ErrInvalidCurrentPassword)

	_, err = f.change(user, nil, "winner1234", "another123")
	require.NoError(t, err, "the first change must stand")
}

func TestChangePasswordMovesToARemainingOrg(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("two-orgs@example.com")
	left, kept := f.org("org-a"), f.org("org-b", user)

	resp, err := f.change(user, &left, "oldpass123", "newpass123")
	require.NoError(t, err)
	claims, err := jwt.Validate(resp.AccessToken)
	require.NoError(t, err)
	require.Equal(t, &kept, claims.CurrentOrgID)
	require.NoError(t, f.refresh(resp.RefreshToken))
}

func TestResetLinkDiesWithAnyPasswordChange(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("reset-link@example.com")
	ctx := context.Background()
	reset := func(token string) error {
		return f.svc.ResetPassword(ctx, token, "reset12345", password.Compare, password.Hash)
	}

	require.NoError(t, f.store.CreatePasswordResetToken(ctx, user, "reset-link@example.com", "link-one", time.Now().Add(time.Hour)))
	_, err := f.change(user, nil, "oldpass123", "newpass123")
	require.NoError(t, err)
	require.EqualError(t, reset("link-one"), "invalid or expired reset link")

	require.NoError(t, f.store.CreatePasswordResetToken(ctx, user, "reset-link@example.com", "link-two", time.Now().Add(time.Hour)))
	require.NoError(t, reset("link-two"))
	require.ErrorIs(t, f.store.ResetUserPassword(ctx, user, "link-two", "hash"), storage.ErrResetTokenInvalid)
}

func TestChangePasswordRefusesTheSamePassword(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("same-password@example.com")
	_, err := f.pool.Exec(context.Background(), `UPDATE trakrf.users SET must_change_password = TRUE WHERE id = $1`, user)
	require.NoError(t, err)

	_, err = f.change(user, nil, "oldpass123", "oldpass123")
	require.ErrorIs(t, err, ErrPasswordUnchanged)
	require.True(t, mustChangePassword(t, f.pool, user))

	ctx := context.Background()
	require.NoError(t, f.store.CreatePasswordResetToken(ctx, user, "same-password@example.com", "same-password-link", time.Now().Add(time.Hour)))
	reset := func(next string) error {
		return f.svc.ResetPassword(ctx, "same-password-link", next, password.Compare, password.Hash)
	}
	require.ErrorIs(t, reset("oldpass123"), ErrPasswordUnchanged)
	require.True(t, mustChangePassword(t, f.pool, user))
	require.NoError(t, reset("newpass123"), "a refusal does not use up the link")
	require.False(t, mustChangePassword(t, f.pool, user))
}

// Deleting an org leaves its memberships, which must not keep a session in it.
func TestDeletedOrgCannotBeUsed(t *testing.T) {
	f := newSessionFixture(t)
	ctx := context.Background()
	user := f.user("deleted-org@example.com")
	gone, live := f.org("org-gone", user), f.org("org-live", user)
	secret := f.session(user, &gone)
	_, err := f.pool.Exec(ctx, `UPDATE trakrf.users SET last_org_id = $2 WHERE id = $1`, user, gone)
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE trakrf.organizations SET deleted_at = NOW() WHERE id = $1`, gone)
	require.NoError(t, err)

	require.Error(t, f.refresh(secret))
	org, err := f.store.GetUserPreferredOrgID(ctx, user)
	require.NoError(t, err)
	require.Equal(t, live, *org, "the next login picks an org that still exists")
}

func TestChangePasswordReportsATooLongPassword(t *testing.T) {
	f := newSessionFixture(t)
	_, err := f.change(f.user("long-password@example.com"), nil, "oldpass123", strings.Repeat("a", 73))
	require.ErrorIs(t, err, password.ErrTooLong)
}

// No new token means no new password: the user would be told the change failed
// while the old password no longer worked.
func TestChangePasswordChangesNothingWhenTheTokenFails(t *testing.T) {
	f := newSessionFixture(t)
	user := f.user("token-fails@example.com")
	session := f.session(user, nil)

	_, err := f.svc.ChangePassword(context.Background(), user, nil, authmodels.ChangePasswordRequest{
		CurrentPassword: "oldpass123", NewPassword: "newpass123",
	}, "", "", password.Compare, password.Hash, func(int, string, *int, time.Time) (string, error) {
		return "", errors.New("cannot sign")
	})
	require.ErrorContains(t, err, "cannot sign")

	require.NoError(t, f.refresh(session))
	_, err = f.change(user, nil, "oldpass123", "newpass123")
	require.NoError(t, err)
}
