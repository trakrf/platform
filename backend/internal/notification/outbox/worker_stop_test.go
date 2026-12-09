package outbox_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
)

// The row is read straight before the send, so a delivery an admin stopped is
// never sent, however its job came to run.
func TestDeliveryWorker_StoppedDeliveryIsNotSent(t *testing.T) {
	adapter := &recordingAdapter{}
	worker, store := newSendWorker(t, notificationdelivery.StatePermanentlyFailed, []byte(`{}`), adapter)
	kind := notificationdelivery.ErrorKindCanceledByAdmin
	store.delivery.LastErrorKind = &kind

	require.NoError(t, worker.Work(context.Background(), newTestJob(1, 6)))
	require.Equal(t, 0, adapter.calls, "a stopped delivery must not be sent")
	require.Equal(t, 0, store.updateCalls, "the stop must stay on record")
}

// A stop that lands while an attempt is out keeps its record when the attempt
// fails, and the job ends instead of waiting or retrying.
func TestDeliveryWorker_StopDuringFailedAttemptEndsTheJob(t *testing.T) {
	for name, sendErr := range map[string]error{
		"refused account": &outbox.ProviderError{Kind: outbox.ErrorAccount},
		"transient":       &outbox.ProviderError{Kind: outbox.ErrorTransient},
		"permanent":       &outbox.ProviderError{Kind: outbox.ErrorPermanent},
	} {
		t.Run(name, func(t *testing.T) {
			adapter := &recordingAdapter{err: sendErr}
			worker, store := newSendWorker(t, notificationdelivery.StateInFlight, []byte(`{}`), adapter)
			store.updateErr = fmt.Errorf("update: %w", notificationdelivery.ErrFinished)

			workErr := worker.Work(context.Background(), newTestJob(1, 6))

			var cancelErr *river.JobCancelError
			require.True(t, errors.As(workErr, &cancelErr), "got %v", workErr)
			var snoozeErr *river.JobSnoozeError
			require.False(t, errors.As(workErr, &snoozeErr))
		})
	}
}
