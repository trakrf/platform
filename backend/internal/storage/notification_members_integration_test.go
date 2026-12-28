//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/testutil"
)

// addNotifyMember inserts a user with an org_users row of the given status
// and returns the user's id.
func addNotifyMember(t *testing.T, db *testutil.TestDB, orgID int, email, status string) int {
	t.Helper()
	ctx := context.Background()
	var userID int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.users (email, name, password_hash) VALUES ($1, $1, 'hash') RETURNING id`,
		email).Scan(&userID))
	_, err := db.AdminPool.Exec(ctx,
		`INSERT INTO trakrf.org_users (org_id, user_id, role, status) VALUES ($1, $2, 'viewer', $3)`,
		orgID, userID, status)
	require.NoError(t, err)
	return userID
}

func listActiveMembers(t *testing.T, db *testutil.TestDB, orgID int) []int {
	t.Helper()
	var ids []int
	require.NoError(t, db.Store.WithOrgTx(context.Background(), orgID, func(tx pgx.Tx) error {
		var err error
		ids, err = db.Store.ListActiveMemberIDsTx(context.Background(), tx, orgID)
		return err
	}))
	return ids
}

func TestListActiveMemberIDsTx_ListsOnlyActiveMembersOfTheOrg(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	var otherOrg int
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		INSERT INTO trakrf.organizations (name, identifier, is_active)
		VALUES ('Other', 'other-org', true) RETURNING id`).Scan(&otherOrg))

	second := addNotifyMember(t, db, orgID, "b@members.test", "active")
	first := addNotifyMember(t, db, orgID, "a@members.test", "active")
	addNotifyMember(t, db, orgID, "inactive@members.test", "inactive")
	addNotifyMember(t, db, orgID, "suspended@members.test", "suspended")
	addNotifyMember(t, db, orgID, "invited@members.test", "invited")
	leftWithOrg := addNotifyMember(t, db, orgID, "org-deleted@members.test", "active")
	_, err := db.AdminPool.Exec(ctx,
		`UPDATE trakrf.org_users SET deleted_at = now() WHERE org_id = $1 AND user_id = $2`, orgID, leftWithOrg)
	require.NoError(t, err)
	deletedUser := addNotifyMember(t, db, orgID, "user-deleted@members.test", "active")
	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.users SET deleted_at = now() WHERE id = $1`, deletedUser)
	require.NoError(t, err)
	addNotifyMember(t, db, otherOrg, "elsewhere@members.test", "active")

	want := []int{second, first}
	if first < second {
		want = []int{first, second}
	}
	require.Equal(t, want, listActiveMembers(t, db, orgID), "active members only, in id order")
}

func TestListActiveMemberIDsTx_NoMembersIsEmptyNotNil(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)

	got := listActiveMembers(t, db, orgID)
	require.NotNil(t, got)
	require.Empty(t, got)
}

// A member listed for an alert cannot be removed until the alert's
// transaction ends, so the alert's rows never name a removed member.
func TestListActiveMemberIDsTx_RemovalWaitsForTheTransaction(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	member := addNotifyMember(t, db, orgID, "held@members.test", "active")

	listed := make(chan struct{})
	release := make(chan struct{})
	txDone := make(chan error, 1)
	go func() {
		txDone <- db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
			ids, err := db.Store.ListActiveMemberIDsTx(ctx, tx, orgID)
			if err != nil {
				return err
			}
			if len(ids) != 1 || ids[0] != member {
				t.Errorf("listed %v, want [%d]", ids, member)
			}
			close(listed)
			<-release
			return nil
		})
	}()
	<-listed

	removed := make(chan error, 1)
	go func() { removed <- db.Store.RemoveMember(ctx, orgID, member) }()

	select {
	case err := <-removed:
		t.Fatalf("removal finished while the member was held: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	require.NoError(t, <-txDone)
	select {
	case err := <-removed:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("removal did not finish after the transaction ended")
	}
	require.Empty(t, listActiveMembers(t, db, orgID))
}

// A member removed before the alert is planned is not listed, even if the
// lookup had to wait for the removal to finish.
func TestListActiveMemberIDsTx_WaitsOutARemovalInFlight(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	staying := addNotifyMember(t, db, orgID, "stays@members.test", "active")
	leaving := addNotifyMember(t, db, orgID, "leaves@members.test", "active")

	// Hold the leaving member the way RemoveMember does, delete the
	// membership, and commit only after the lookup has started waiting.
	removal, err := db.AdminPool.Begin(ctx)
	require.NoError(t, err)
	defer removal.Rollback(ctx)
	_, err = removal.Exec(ctx, `SELECT 1 FROM trakrf.users WHERE id = $1 FOR UPDATE`, leaving)
	require.NoError(t, err)
	_, err = removal.Exec(ctx, `DELETE FROM trakrf.org_users WHERE org_id = $1 AND user_id = $2`, orgID, leaving)
	require.NoError(t, err)

	got := make(chan []int, 1)
	go func() { got <- listActiveMembers(t, db, orgID) }()
	select {
	case ids := <-got:
		t.Fatalf("lookup did not wait for the removal: %v", ids)
	case <-time.After(300 * time.Millisecond):
	}

	require.NoError(t, removal.Commit(ctx))
	select {
	case ids := <-got:
		require.Equal(t, []int{staying}, ids)
	case <-time.After(5 * time.Second):
		t.Fatal("lookup did not finish after the removal committed")
	}
}
