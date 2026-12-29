//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// waitForLockWaiters waits until at least n sessions on the test database are
// blocked on a lock.
func waitForLockWaiters(t *testing.T, db *testutil.TestDB, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int
		err := db.AdminPool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting >= n
	}, 10*time.Second, 20*time.Millisecond, "want %d sessions waiting on a lock", n)
}

// Removing a member waits for an in-app alert being written for them, then
// succeeds; the alert is kept.
func TestNotificationDelivery_RemoveMemberWaitsForAnOpenInAppInsert(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	member := createDeliveryMember(t, db, orgID, "open-insert@acme.test")

	written := make(chan struct{})
	release := make(chan struct{})
	inserted := make(chan error, 1)
	go func() {
		inserted <- db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
			_, _, err := db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
				DeliveryID: "open:member:in_app",
				Channel:    notificationdelivery.ChannelInApp,
				State:      notificationdelivery.StatePending,
				UserID:     &member,
			})
			close(written)
			if err != nil {
				return err
			}
			<-release
			return nil
		})
	}()
	<-written

	removed := make(chan error, 1)
	go func() { removed <- db.Store.RemoveMember(ctx, orgID, member) }()
	waitForLockWaiters(t, db, 1)

	close(release)
	require.NoError(t, <-inserted)
	require.NoError(t, <-removed, "the removal waits for the insert, it does not fail")
	_, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "open:member:in_app")
	require.NoError(t, err)
}

// An in-app alert written while a member is being removed waits for the
// removal and is then refused. Locking the membership before the user would
// deadlock here: the removal holds the user and wants the membership.
func TestNotificationDelivery_InAppInsertDuringRemovalIsRefused(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	member := createDeliveryMember(t, db, orgID, "mid-removal@acme.test")

	// Hold the membership so RemoveMember stops after locking the user.
	hold, err := db.AdminPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = hold.Rollback(ctx) }()
	_, err = hold.Exec(ctx,
		`SELECT 1 FROM trakrf.org_users WHERE org_id = $1 AND user_id = $2 FOR SHARE`, orgID, member)
	require.NoError(t, err)

	removed := make(chan error, 1)
	go func() { removed <- db.Store.RemoveMember(ctx, orgID, member) }()
	waitForLockWaiters(t, db, 1)

	inserted := make(chan error, 1)
	go func() { inserted <- insertInApp(t, db, orgID, member, "mid-removal:member:in_app") }()
	waitForLockWaiters(t, db, 2)

	require.NoError(t, hold.Commit(ctx))
	require.NoError(t, <-removed)
	requireForeignKeyViolation(t, <-inserted)
}
