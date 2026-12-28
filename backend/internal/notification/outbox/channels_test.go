package outbox_test

import (
	"context"
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
)

func TestByChannel_SendsThroughTheChannelsAdapter(t *testing.T) {
	email := &recordingAdapter{result: outbox.Result{ProviderMessageID: "email-1"}}
	inApp := &recordingAdapter{}
	adapters := outbox.ByChannel{
		notificationdelivery.ChannelEmail: email,
		notificationdelivery.ChannelSMS:   email,
		notificationdelivery.ChannelInApp: inApp,
	}

	got, err := adapters.Send(context.Background(), outbox.Command{DeliveryID: "d-1", Channel: notificationdelivery.ChannelEmail})
	require.NoError(t, err)
	require.Equal(t, "email-1", got.ProviderMessageID)
	require.Equal(t, 1, email.calls)

	_, err = adapters.Send(context.Background(), outbox.Command{DeliveryID: "d-2", Channel: notificationdelivery.ChannelInApp})
	require.NoError(t, err)
	require.Equal(t, 1, inApp.calls)
	require.Equal(t, "d-2", inApp.got.DeliveryID)
	require.Equal(t, 1, email.calls, "an in-app delivery never reaches the email adapter")
}

func TestByChannel_ReturnsTheAdaptersError(t *testing.T) {
	boom := errors.New("boom")
	adapters := outbox.ByChannel{notificationdelivery.ChannelSMS: &recordingAdapter{err: boom}}

	_, err := adapters.Send(context.Background(), outbox.Command{Channel: notificationdelivery.ChannelSMS})
	require.ErrorIs(t, err, boom)
}

func TestByChannel_ChannelWithoutAdapterFailsPermanently(t *testing.T) {
	email := &recordingAdapter{}
	adapters := outbox.ByChannel{notificationdelivery.ChannelEmail: email}

	_, err := adapters.Send(context.Background(), outbox.Command{DeliveryID: "d-3", Channel: notificationdelivery.ChannelInApp})
	require.Error(t, err)
	require.Equal(t, outbox.DeliveryPermanentFailure, outbox.ClassifyOutcome(err))
	var reasoner outbox.ErrorReasoner
	require.ErrorAs(t, err, &reasoner)
	require.Equal(t, "channel_unsupported", reasoner.ErrorReason())
	require.Zero(t, email.calls)
}

func TestByChannel_UnsupportedChannelIsRecordedAsItsReason(t *testing.T) {
	adapter := &recordingAdapter{}
	_, store := newSendWorker(t, notificationdelivery.StatePending, []byte(`{}`), adapter)
	metrics, err := outbox.NewMetrics(prometheus.NewRegistry())
	require.NoError(t, err)
	worker := outbox.NewDeliveryWorker(store, outbox.ByChannel{}, metrics)

	err = worker.Work(context.Background(), newTestJob(1, 6))
	require.Error(t, err)
	require.Equal(t, notificationdelivery.StatePermanentlyFailed, store.gotState)
	require.NotNil(t, store.gotErrorKind)
	require.Equal(t, "channel_unsupported", *store.gotErrorKind)
}
