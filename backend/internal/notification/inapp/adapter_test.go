package inapp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/inapp"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
	"github.com/trakrf/platform/backend/internal/notification/routing"
)

func message(t *testing.T, title, body string) []byte {
	t.Helper()
	b, err := json.Marshal(routing.InAppMessage{Title: title, Body: body})
	require.NoError(t, err)
	return b
}

func inAppCmd(payload []byte) outbox.Command {
	return outbox.Command{
		DeliveryID: "d-1", PublicID: 5, OrgID: 42, Channel: notificationdelivery.ChannelInApp,
		EventID: 9, AssetID: 77, UserID: 31, Payload: payload,
	}
}

func TestAdapter_ValidMessageIsDelivered(t *testing.T) {
	a := inapp.New(zerolog.Nop())

	res, err := a.Send(context.Background(), inAppCmd(message(t, "Forklift 7 triggered an alarm", "At Dock 3.")))
	require.NoError(t, err)
	require.Equal(t, outbox.Result{}, res, "there is no provider, so no message id")
	require.Equal(t, outbox.DeliveryDelivered, outbox.ClassifyOutcome(err))
}

func TestAdapter_RefusesWhatItCannotShow(t *testing.T) {
	cases := []struct {
		name   string
		cmd    func(t *testing.T) outbox.Command
		reason string
	}{
		{"empty payload", func(*testing.T) outbox.Command { return inAppCmd(nil) }, "invalid_payload"},
		{"not json", func(*testing.T) outbox.Command { return inAppCmd([]byte("{not json")) }, "invalid_payload"},
		{"json but not an object", func(*testing.T) outbox.Command { return inAppCmd([]byte(`"text"`)) }, "invalid_payload"},
		{"empty title", func(t *testing.T) outbox.Command { return inAppCmd(message(t, "", "body")) }, "invalid_payload"},
		{"blank title", func(t *testing.T) outbox.Command { return inAppCmd(message(t, "  ", "body")) }, "invalid_payload"},
		{"empty body", func(t *testing.T) outbox.Command { return inAppCmd(message(t, "title", "")) }, "invalid_payload"},
		{"email delivery", func(t *testing.T) outbox.Command {
			c := inAppCmd(message(t, "title", "body"))
			c.Channel = notificationdelivery.ChannelEmail
			return c
		}, "channel_mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			a := inapp.New(zerolog.New(&logs))

			_, err := a.Send(context.Background(), tc.cmd(t))
			require.Error(t, err)
			require.Equal(t, outbox.DeliveryPermanentFailure, outbox.ClassifyOutcome(err))
			var reasoner outbox.ErrorReasoner
			require.ErrorAs(t, err, &reasoner)
			require.Equal(t, tc.reason, reasoner.ErrorReason())
			require.Contains(t, logs.String(), tc.reason)
			require.Contains(t, logs.String(), `"delivery_id":"d-1"`)
		})
	}
}

func TestAdapter_NeverLogsTheMessage(t *testing.T) {
	var logs bytes.Buffer
	a := inapp.New(zerolog.New(&logs))
	cmd := inAppCmd(message(t, "SECRET-TITLE", ""))

	_, err := a.Send(context.Background(), cmd)
	require.Error(t, err)
	require.NotContains(t, logs.String(), "SECRET-TITLE")
	require.NotContains(t, err.Error(), "SECRET-TITLE")
}
