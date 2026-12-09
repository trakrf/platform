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

// seedDeliveryWithJob writes one delivery row and its River job through the
// superuser pool. jobState "" means the row has no job.
func seedDeliveryWithJob(t *testing.T, db *testutil.TestDB, orgID int, deliveryID, state string, errorKind *string, createdAt time.Time, jobState string) (rowID int64, jobID *int64) {
	t.Helper()
	ctx := context.Background()
	if jobState != "" {
		var id int64
		require.NoError(t, db.AdminPool.QueryRow(ctx, `
			INSERT INTO trakrf.river_job (args, kind, max_attempts, state, scheduled_at)
			VALUES ('{}', 'notification_delivery_fixture', 6, $1, now() + interval '5 minutes')
			RETURNING id`, jobState).Scan(&id))
		jobID = &id
	}
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		INSERT INTO trakrf.notification_deliveries
			(org_id, delivery_id, channel, state, last_error_kind, river_job_id, created_at)
		VALUES ($1, $2, 'email', $3, $4, $5, $6)
		RETURNING id`, orgID, deliveryID, state, errorKind, jobID, createdAt).Scan(&rowID))
	return rowID, jobID
}

func deliveryRow(t *testing.T, db *testutil.TestDB, id int64) (state string, errorKind *string, finalized bool) {
	t.Helper()
	require.NoError(t, db.AdminPool.QueryRow(context.Background(), `
		SELECT state, last_error_kind, finalized_at IS NOT NULL
		FROM trakrf.notification_deliveries WHERE id = $1`, id).Scan(&state, &errorKind, &finalized))
	return state, errorKind, finalized
}

func TestWaitingNotificationDeliveries_ListCountsPerOrg(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	account, transient := "account", "transient"
	orgA := createOrg(t, db.AdminPool, "Waiting Org A", "waiting-org-a")
	orgB := createOrg(t, db.AdminPool, "Waiting Org B", "waiting-org-b")
	createOrg(t, db.AdminPool, "Quiet Org", "quiet-org")
	oldest := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

	seedDeliveryWithJob(t, db, orgA, "a1", "in_flight", &account, oldest, "scheduled")
	seedDeliveryWithJob(t, db, orgA, "a2", "in_flight", &account, oldest.Add(time.Hour), "scheduled")
	seedDeliveryWithJob(t, db, orgA, "a3", "in_flight", &transient, oldest.Add(-time.Hour), "retryable")
	seedDeliveryWithJob(t, db, orgA, "a4", "delivered", nil, oldest.Add(-time.Hour), "")
	seedDeliveryWithJob(t, db, orgB, "b1", "in_flight", &account, oldest.Add(2*time.Hour), "scheduled")

	got, err := db.Store.ListWaitingNotificationDeliveries(ctx)
	require.NoError(t, err)
	require.Len(t, got, 2, "an org with nothing waiting is left out")
	byOrg := map[int]notificationdelivery.OrgWaiting{}
	for _, w := range got {
		byOrg[w.OrgID] = w
	}
	require.Equal(t, "Waiting Org A", byOrg[orgA].OrgName)
	require.Equal(t, 2, byOrg[orgA].Count, "only rows held on our account count")
	require.True(t, oldest.Equal(byOrg[orgA].OldestWaitingSince))
	require.Equal(t, 1, byOrg[orgB].Count)
}

func TestWaitingNotificationDeliveries_StopOneOrgLeavesOthersWaiting(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	account, transient := "account", "transient"
	orgA := createOrg(t, db.AdminPool, "Stop Org A", "stop-org-a")
	orgB := createOrg(t, db.AdminPool, "Stop Org B", "stop-org-b")
	now := time.Now()

	a1, job1 := seedDeliveryWithJob(t, db, orgA, "a1", "in_flight", &account, now, "scheduled")
	a2, _ := seedDeliveryWithJob(t, db, orgA, "a2", "in_flight", &account, now, "")
	retrying, _ := seedDeliveryWithJob(t, db, orgA, "a3", "in_flight", &transient, now, "retryable")
	working, _ := seedDeliveryWithJob(t, db, orgA, "a4", "in_flight", &account, now, "running")
	other, _ := seedDeliveryWithJob(t, db, orgB, "b1", "in_flight", &account, now, "scheduled")

	var stopped int
	var jobIDs []int64
	require.NoError(t, db.Store.WithOrgTx(ctx, orgA, func(tx pgx.Tx) error {
		var err error
		stopped, jobIDs, err = db.Store.StopWaitingNotificationDeliveriesTx(ctx, tx, orgA)
		return err
	}))

	require.Equal(t, 2, stopped)
	require.Equal(t, []int64{*job1}, jobIDs, "only jobs that exist and are not being worked are returned to cancel")
	for _, id := range []int64{a1, a2} {
		state, kind, finalized := deliveryRow(t, db, id)
		require.Equal(t, "permanently_failed", state)
		require.NotNil(t, kind)
		require.Equal(t, notificationdelivery.ErrorKindCanceledByAdmin, *kind)
		require.True(t, finalized)
	}
	state, _, _ := deliveryRow(t, db, retrying)
	require.Equal(t, "in_flight", state, "a delivery retrying for another reason is not waiting on our account")
	state, _, _ = deliveryRow(t, db, working)
	require.Equal(t, "in_flight", state, "an attempt being worked right now records its own outcome")
	state, kind, _ := deliveryRow(t, db, other)
	require.Equal(t, "in_flight", state, "another org is untouched")
	require.Equal(t, "account", *kind)
}

func TestUpdateNotificationDeliveryState_DoesNotUndoAStop(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := createOrg(t, db.AdminPool, "Undo Org", "undo-org")
	stoppedKind := notificationdelivery.ErrorKindCanceledByAdmin
	account := "account"

	held, _ := seedDeliveryWithJob(t, db, orgID, "held", "permanently_failed", &stoppedKind, time.Now(), "")
	err := db.Store.UpdateNotificationDeliveryState(ctx, orgID, held, notificationdelivery.StateInFlight, &account, nil)
	require.ErrorIs(t, err, notificationdelivery.ErrFinished)
	state, kind, _ := deliveryRow(t, db, held)
	require.Equal(t, "permanently_failed", state)
	require.Equal(t, stoppedKind, *kind)

	// A message that did go out is recorded as sent, stop or not.
	sent, _ := seedDeliveryWithJob(t, db, orgID, "sent", "permanently_failed", &stoppedKind, time.Now(), "")
	msgID := "pm-1"
	require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, sent, notificationdelivery.StateDelivered, nil, &msgID))
	state, kind, _ = deliveryRow(t, db, sent)
	require.Equal(t, "delivered", state)
	require.Nil(t, kind)
}
