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

// A held delivery survives a restart with a fixed key, keeps all its normal
// attempts, and is then sent once.
func TestWorker_HeldDeliveryIsSentOnceAfterAccountIsFixed(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	metrics, err := outbox.NewMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	const deliveryID = "evt-held:c1:email"
	jobRow := func() (state string, attempt int) {
		require.NoError(t, db.AdminPool.QueryRow(ctx,
			`SELECT state, attempt FROM trakrf.river_job WHERE kind = $1`, outbox.DeliveryJobArgs{}.Kind(),
		).Scan(&state, &attempt))
		return state, attempt
	}

	var refused int32
	badKey, err := outbox.NewRuntime(db.AppPool, failingCountingAdapter{
		count: &refused, err: &outbox.ProviderError{Kind: outbox.ErrorAccount},
	}, db.Store, metrics)
	require.NoError(t, err)
	require.NoError(t, badKey.Start(ctx))
	require.NoError(t, outbox.Enqueue(ctx, db.Store, alwaysEntitled{}, badKey.Client, metrics, outbox.Command{
		DeliveryID: deliveryID, OrgID: orgID, Channel: notificationdelivery.ChannelEmail,
	}))
	require.Eventually(t, func() bool {
		state, _ := jobRow()
		return atomic.LoadInt32(&refused) == 1 && state == "scheduled"
	}, 5*time.Second, 50*time.Millisecond)
	require.NoError(t, badKey.Stop(ctx))

	_, attempt := jobRow()
	require.Zero(t, attempt, "waiting must not use up an attempt")
	d, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, deliveryID)
	require.NoError(t, err)
	require.Equal(t, notificationdelivery.StateInFlight, d.State)
	require.Nil(t, d.FinalizedAt)

	// Bring the next try forward instead of waiting five minutes.
	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.river_job SET scheduled_at = now(), state = 'available'`)
	require.NoError(t, err)
	var sent int32
	goodKey, err := outbox.NewRuntime(db.AppPool, countingAdapter{
		count: &sent, result: outbox.Result{ProviderMessageID: "resend-msg-held"},
	}, db.Store, metrics)
	require.NoError(t, err)
	require.NoError(t, goodKey.Start(ctx))
	defer goodKey.Stop(ctx)

	require.Eventually(t, func() bool {
		state, _ := jobRow()
		return state == "completed"
	}, 5*time.Second, 50*time.Millisecond)
	require.EqualValues(t, 1, atomic.LoadInt32(&sent))
	d, err = db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, deliveryID)
	require.NoError(t, err)
	require.Equal(t, notificationdelivery.StateDelivered, d.State)
	require.Nil(t, d.LastErrorKind)
}
