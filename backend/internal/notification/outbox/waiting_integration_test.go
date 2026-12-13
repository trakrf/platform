//go:build integration

package outbox_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
	"github.com/trakrf/platform/backend/internal/testutil"
)

type waitingFixture struct {
	t       *testing.T
	db      *testutil.TestDB
	metrics *outbox.Metrics
	orgA    int
	orgB    int
	runtime *outbox.Runtime
}

// newWaitingFixture queues one delivery for each of two orgs against a refused
// account and returns once both are waiting.
func newWaitingFixture(t *testing.T) waitingFixture {
	t.Helper()
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	metrics, err := outbox.NewMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	f := waitingFixture{t: t, db: db, metrics: metrics, orgA: testutil.CreateTestAccount(t, db.AdminPool)}
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Other Org', 'other-org', true) RETURNING id`,
	).Scan(&f.orgB))

	var refused int32
	f.runtime, err = outbox.NewRuntime(db.AppPool, failingCountingAdapter{
		count: &refused, err: &outbox.ProviderError{Kind: outbox.ErrorAccount},
	}, db.Store, metrics)
	require.NoError(t, err)
	require.NoError(t, f.runtime.Start(ctx))
	for _, orgID := range []int{f.orgA, f.orgB} {
		require.NoError(t, outbox.Enqueue(ctx, db.Store, alwaysEntitled{}, f.runtime.Client, metrics, outbox.Command{
			DeliveryID: "evt-wait:c1:email", OrgID: orgID, Channel: notificationdelivery.ChannelEmail,
		}))
	}
	require.Eventually(t, func() bool {
		return atomic.LoadInt32(&refused) == 2 && f.jobState(f.orgA) == "scheduled" && f.jobState(f.orgB) == "scheduled"
	}, 5*time.Second, 50*time.Millisecond)
	require.NoError(t, f.runtime.Stop(ctx))
	return f
}

func (f waitingFixture) delivery(orgID int) *notificationdelivery.NotificationDelivery {
	d, err := f.db.Store.GetNotificationDeliveryByDeliveryID(context.Background(), orgID, "evt-wait:c1:email")
	require.NoError(f.t, err)
	return d
}

func (f waitingFixture) jobState(orgID int) string {
	var state string
	require.NoError(f.t, f.db.AdminPool.QueryRow(context.Background(),
		`SELECT state FROM trakrf.river_job WHERE id = $1`, *f.delivery(orgID).RiverJobID).Scan(&state))
	return state
}

func (f waitingFixture) requireStopped(orgID int) {
	d := f.delivery(orgID)
	require.Equal(f.t, notificationdelivery.StatePermanentlyFailed, d.State)
	require.NotNil(f.t, d.LastErrorKind)
	require.Equal(f.t, notificationdelivery.ErrorKindCanceledByAdmin, *d.LastErrorKind)
	require.NotNil(f.t, d.FinalizedAt)
	require.Equal(f.t, "cancelled", f.jobState(orgID))
}

func TestWaitingDeliveries_StopOneOrg(t *testing.T) {
	f := newWaitingFixture(t)
	ctx := context.Background()
	waiting := outbox.NewWaitingDeliveries(f.db.Store, f.runtime.Client)

	list, err := waiting.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)

	stopped, err := waiting.StopOrg(ctx, f.orgA)
	require.NoError(t, err)
	require.Equal(t, 1, stopped)
	f.requireStopped(f.orgA)
	require.Equal(t, notificationdelivery.StateInFlight, f.delivery(f.orgB).State, "another org keeps waiting")
	require.Equal(t, "scheduled", f.jobState(f.orgB))

	list, err = waiting.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, f.orgB, list[0].OrgID)

	// The account is fixed and every job wakes, the stopped one included, as
	// if its cancel had been missed. Only the other org's alert is sent.
	_, err = f.db.AdminPool.Exec(ctx, `UPDATE trakrf.river_job
		SET state = 'available', scheduled_at = now(), finalized_at = NULL`)
	require.NoError(t, err)
	var sent int32
	goodKey, err := outbox.NewRuntime(f.db.AppPool, countingAdapter{
		count: &sent, result: outbox.Result{ProviderMessageID: "resend-msg-after-stop"},
	}, f.db.Store, f.metrics)
	require.NoError(t, err)
	require.NoError(t, goodKey.Start(ctx))
	defer goodKey.Stop(ctx)

	require.Eventually(t, func() bool {
		return f.jobState(f.orgA) == "completed" && f.jobState(f.orgB) == "completed"
	}, 5*time.Second, 50*time.Millisecond)
	require.EqualValues(t, 1, atomic.LoadInt32(&sent), "a stopped alert is never sent")
	d := f.delivery(f.orgA)
	require.Equal(t, notificationdelivery.StatePermanentlyFailed, d.State)
	require.Equal(t, notificationdelivery.ErrorKindCanceledByAdmin, *d.LastErrorKind)
	require.Equal(t, notificationdelivery.StateDelivered, f.delivery(f.orgB).State)
}

func TestWaitingDeliveries_StopAll(t *testing.T) {
	f := newWaitingFixture(t)
	ctx := context.Background()
	waiting := outbox.NewWaitingDeliveries(f.db.Store, f.runtime.Client)

	stopped, err := waiting.StopAll(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, stopped)
	f.requireStopped(f.orgA)
	f.requireStopped(f.orgB)

	stopped, err = waiting.StopAll(ctx)
	require.NoError(t, err)
	require.Zero(t, stopped, "stopping twice finds nothing left")
	list, err := waiting.List(ctx)
	require.NoError(t, err)
	require.Empty(t, list)
}
