package storage

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/trakrf/platform/backend/internal/notification/email"
)

// EmailCallbackConsumer records verified platform events without tenant context.
// Ownership resolution belongs to a downstream workflow, not the callback inbox.
func (s *Storage) EmailCallbackConsumer() email.CallbackConsumer {
	return &emailCallbackConsumer{store: s}
}

type emailCallbackConsumer struct{ store *Storage }

func (c *emailCallbackConsumer) HandleEvent(ctx context.Context, event email.CallbackEvent) error {
	if strings.TrimSpace(event.Provider) == "" || strings.TrimSpace(event.ProviderEventID) == "" ||
		strings.TrimSpace(event.ProviderMessageID) == "" || event.OccurredAt.IsZero() || event.ReceivedAt.IsZero() {
		return errors.New("invalid email callback event")
	}
	switch event.Type {
	case email.EventDelivered, email.EventFailed, email.EventBounced, email.EventComplained, email.EventSuppressed:
	default:
		return errors.New("invalid email callback event")
	}
	reasonType, reasonSubtype := strings.TrimSpace(event.ReasonType), strings.TrimSpace(event.ReasonSubtype)
	if utf8.RuneCountInString(reasonType) > email.MaxReasonLength || utf8.RuneCountInString(reasonSubtype) > email.MaxReasonLength {
		return errors.New("invalid email callback event")
	}
	if (reasonType != "" && event.Type != email.EventBounced && event.Type != email.EventSuppressed) ||
		(reasonSubtype != "" && event.Type != email.EventBounced) {
		return errors.New("invalid email callback event")
	}
	// Stay within the HTTP server's write deadline during database contention.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// One insert arbitrates concurrent replicas. Replays never overwrite the
	// first receipt or discard distinct events for the same message. The
	// delivery outcome is recomputed in the same transaction, so a failure
	// leaves a retryable webhook and a replay re-applies it.
	// Delivered counts too: it cancels a soft bounce.
	var deliveries []outcomeDelivery
	err := pgx.BeginFunc(ctx, c.store.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO trakrf.email_callback_events
  (provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at, reason_type, reason_subtype)
  VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''))
  ON CONFLICT (provider, provider_event_id) DO NOTHING`,
			event.Provider, event.ProviderEventID, event.ProviderMessageID, event.Type, event.OccurredAt.UTC(), event.ReceivedAt.UTC(),
			reasonType, reasonSubtype); err != nil {
			return err
		}
		var err error
		deliveries, err = applyEmailOutcomeTx(ctx, tx, event.ProviderMessageID)
		return err
	})
	if err == nil {
		// Blocked after the commit, so a failure here keeps the event and the
		// outcome. It is still reported: the provider sends the event again and
		// the replay retries the block.
		err = c.store.blockEmailAddresses(ctx, deliveries)
	}
	if err != nil {
		// Database errors can contain event identities. Never expose the cause.
		return errors.New("email callback persistence failed")
	}
	return nil
}
