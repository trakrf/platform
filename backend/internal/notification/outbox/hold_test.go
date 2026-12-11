package outbox_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
)

// A refused account must not cost anyone their alerts: they wait in the queue,
// for a bounded time, until the account works again.
func TestDeliveryWorker_AccountFailureHoldsDelivery(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		name     string
		age      time.Duration
		attempt  int
		wantWait time.Duration // 0 = given up
	}{
		{"new alert", 0, 1, 5 * time.Minute},
		{"within the first hour", 50 * time.Minute, 1, 5 * time.Minute},
		{"after the first hour", 2 * time.Hour, 1, 15 * time.Minute},
		{"nearly seven days old", 7*day - time.Hour, 1, 15 * time.Minute},
		{"next try would be past seven days", 7*day - time.Minute, 1, 0},
		{"older than seven days", 8 * day, 1, 0},
		// Attempt 2 or later: an earlier try may have been accepted, and the
		// provider only recognises a repeat for 24 hours.
		{"earlier attempt, same day", 2 * time.Hour, 2, 15 * time.Minute},
		{"earlier attempt, next try would be past a day", day - time.Minute, 2, 0},
		{"last attempt of the normal ladder still waits", time.Hour, 6, 15 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adapter := &recordingAdapter{err: &outbox.ProviderError{Kind: outbox.ErrorAccount}}
			worker, store := newSendWorker(t, notificationdelivery.StatePending, []byte(`{}`), adapter)
			store.delivery.CreatedAt = time.Now().Add(-tt.age)

			workErr := worker.Work(context.Background(), newTestJob(tt.attempt, 6))

			require.Equal(t, 1, store.updateCalls)
			require.NotNil(t, store.gotErrorKind)
			require.Equal(t, "account", *store.gotErrorKind)
			var snooze *river.JobSnoozeError
			var cancel *river.JobCancelError
			if tt.wantWait == 0 {
				require.True(t, errors.As(workErr, &cancel), "got %v", workErr)
				require.Equal(t, notificationdelivery.StatePermanentlyFailed, store.gotState)
				return
			}
			require.True(t, errors.As(workErr, &snooze), "got %v", workErr)
			require.Equal(t, tt.wantWait, snooze.Duration)
			require.Equal(t, notificationdelivery.StateInFlight, store.gotState)
		})
	}
}

func TestDeliveryWorker_HeldAndExpiredDeliveriesAreCountedSeparately(t *testing.T) {
	for _, tt := range []struct {
		age  time.Duration
		want string
	}{{0, "held"}, {8 * 24 * time.Hour, "permanent_failure"}} {
		t.Run(tt.want, func(t *testing.T) {
			adapter := &recordingAdapter{err: &outbox.ProviderError{Kind: outbox.ErrorAccount}}
			worker, store, registry := newSendWorkerWithRegistry(t, notificationdelivery.StatePending, []byte(`{}`), adapter)
			store.delivery.CreatedAt = time.Now().Add(-tt.age)

			require.Error(t, worker.Work(context.Background(), newTestJob(1, 6)))

			families, err := registry.Gather()
			require.NoError(t, err)
			got := map[string]float64{}
			for _, family := range families {
				if family.GetName() == "trakrf_outbox_deliveries_total" {
					for _, metric := range family.GetMetric() {
						got[metric.GetLabel()[0].GetValue()] = metric.GetCounter().GetValue()
					}
				}
			}
			require.Equal(t, map[string]float64{tt.want: 1}, got)
		})
	}
}
