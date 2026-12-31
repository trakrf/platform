//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/user"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// TRA-958: UpdateUser used to fall through to a wrapped pgx error on a unique
// violation, which made the 409 branch in the users handlers unreachable and
// surfaced a colliding email as a 500.
func TestUpdateUser_DuplicateEmailReturnsSentinel(t *testing.T) {
	store := testutil.SetupTestDatabase(t)
	ctx := context.Background()

	// The email this test collides with; the row exists only to occupy it.
	insertUser(t, store, "taken-tra958@example.com", "Taken")

	mover := insertUser(t, store, "mover-tra958@example.com", "Mover")

	email := "taken-tra958@example.com"
	got, err := store.UpdateUser(ctx, mover.ID, user.UpdateUserRequest{Email: &email})
	require.Nil(t, got)
	require.ErrorIs(t, err, modelerrors.ErrUserDuplicateEmail)
}

// A rename that collides with nothing still has to work — the mapping above
// must not swallow ordinary updates.
func TestUpdateUser_RenameSucceeds(t *testing.T) {
	store := testutil.SetupTestDatabase(t)
	ctx := context.Background()

	created := insertUser(t, store, "rename-tra958@example.com", "Before")

	name := "After"
	got, err := store.UpdateUser(ctx, created.ID, user.UpdateUserRequest{Name: &name})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "After", got.Name)
	require.Equal(t, "rename-tra958@example.com", got.Email)
}

func TestUpdateUser_NewEmailEndsResetLinks(t *testing.T) {
	store := testutil.SetupTestDatabase(t)
	ctx := context.Background()
	u := insertUser(t, store, "old-mailbox@example.com", "Mover")
	require.NoError(t, store.CreatePasswordResetToken(ctx, u.ID, "old-mailbox@example.com", "sent-to-old", time.Now().Add(time.Hour)))

	name := "Renamed"
	_, err := store.UpdateUser(ctx, u.ID, user.UpdateUserRequest{Name: &name})
	require.NoError(t, err)
	link, err := store.GetPasswordResetToken(ctx, "sent-to-old")
	require.NoError(t, err)
	require.NotNil(t, link, "a rename leaves the link alone")

	email := "new-mailbox@example.com"
	_, err = store.UpdateUser(ctx, u.ID, user.UpdateUserRequest{Email: &email})
	require.NoError(t, err)
	link, err = store.GetPasswordResetToken(ctx, "sent-to-old")
	require.NoError(t, err)
	require.Nil(t, link)

	require.Error(t, store.CreatePasswordResetToken(ctx, u.ID, "old-mailbox@example.com", "late", time.Now().Add(time.Hour)),
		"a request that looked the user up before the change")
}

// The link is stored while the email change waits for the user row.
func TestUpdateUser_NewEmailEndsAResetLinkBeingCreated(t *testing.T) {
	store := testutil.SetupTestDatabase(t)
	ctx := context.Background()
	pool := store.Pool().(*pgxpool.Pool)
	u := insertUser(t, store, "old-mailbox@example.com", "Mover")

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SELECT 1 FROM trakrf.users WHERE id = $1 FOR SHARE`, u.ID)
	require.NoError(t, err)

	updated := make(chan error, 1)
	go func() {
		email := "new-mailbox@example.com"
		_, err := store.UpdateUser(ctx, u.ID, user.UpdateUserRequest{Email: &email})
		updated <- err
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting)
		return err == nil && waiting
	}, 10*time.Second, 20*time.Millisecond, "the update waits for the row")

	_, err = tx.Exec(ctx, `INSERT INTO trakrf.password_reset_tokens (user_id, token, expires_at)
		VALUES ($1, 'in-flight', NOW() + INTERVAL '1 hour')`, u.ID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
	require.NoError(t, <-updated)

	link, err := store.GetPasswordResetToken(ctx, "in-flight")
	require.NoError(t, err)
	require.Nil(t, link)
}
