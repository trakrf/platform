// Package inapp is the outbox.ChannelAdapter for alerts shown in the app to
// an org member. There is no provider: the delivery row is the alert, so a
// send that finds a message it can show succeeds, and the worker records the
// delivery as delivered, which is what puts it in the member's inbox.
package inapp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
	"github.com/trakrf/platform/backend/internal/notification/routing"
)

// Failure reasons recorded as last_error_kind.
const (
	reasonInvalidPayload  = "invalid_payload"
	reasonChannelMismatch = "channel_mismatch"
)

// Adapter delivers in-app alerts.
type Adapter struct {
	log zerolog.Logger
}

var _ outbox.ChannelAdapter = (*Adapter)(nil)

func New(log zerolog.Logger) *Adapter {
	return &Adapter{log: log}
}

// Send checks that the stored message can be shown. Every failure is
// permanent: the same payload fails the same way on a retry.
func (a *Adapter) Send(_ context.Context, cmd outbox.Command) (outbox.Result, error) {
	if cmd.Channel != notificationdelivery.ChannelInApp {
		return outbox.Result{}, a.fail(cmd, reasonChannelMismatch)
	}
	var msg routing.InAppMessage
	if len(cmd.Payload) == 0 || json.Unmarshal(cmd.Payload, &msg) != nil {
		return outbox.Result{}, a.fail(cmd, reasonInvalidPayload)
	}
	if strings.TrimSpace(msg.Title) == "" || strings.TrimSpace(msg.Body) == "" {
		return outbox.Result{}, a.fail(cmd, reasonInvalidPayload)
	}
	return outbox.Result{}, nil
}

// fail logs the failure without the message and returns it as an error.
func (a *Adapter) fail(cmd outbox.Command, reason string) error {
	a.log.Error().
		Str("delivery_id", cmd.DeliveryID).
		Int("org_id", cmd.OrgID).
		Str("channel", string(cmd.Channel)).
		Str("error_kind", reason).
		Msg("in-app notification not delivered")
	return &Error{Reason: reason}
}

// Error is a permanent failure with a bounded reason; it never carries the
// message text.
type Error struct {
	Reason string
}

func (e *Error) Error() string {
	return fmt.Sprintf("in-app notification %s failure", e.Reason)
}

// ErrorReason is the last_error_kind label to record.
func (e *Error) ErrorReason() string { return e.Reason }

// Unwrap lets outbox.ClassifyOutcome see a permanent failure.
func (e *Error) Unwrap() error { return &outbox.ProviderError{Kind: outbox.ErrorPermanent} }
