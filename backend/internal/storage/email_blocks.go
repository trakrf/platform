package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// blockEmailAddressSQL stops sending to the address an email went to, in the
// delivery's own org, when the provider reported a hard bounce, a spam
// complaint or a send refused by its suppression list. A temporary,
// undetermined or unlabelled bounce blocks nothing.
//
// The labels are Resend's: data.bounce.type "Permanent", data.bounce.subType
// "Suppressed", stored by the webhook as reason_type / reason_subtype. If real
// payloads label them differently, change the comparisons here.
//
// The row links to the deciding callback. A message blocks an address at most
// once per reason: after an operator clears it, a replayed or repeated event
// for the same message does not block it again. Runs with org context $2.
const blockEmailAddressSQL = `
INSERT INTO trakrf.notification_suppressions
    (org_id, channel, address, reason, email_provider, email_provider_event_id)
SELECT d.org_id, 'email', btrim(d.payload->>'to'), b.reason, b.provider, b.provider_event_id
  FROM trakrf.notification_deliveries d
  CROSS JOIN LATERAL (
        SELECT DISTINCT ON (reason) e.provider, e.provider_event_id, k.reason
          FROM trakrf.email_callback_events e
          CROSS JOIN LATERAL (SELECT CASE e.event_type WHEN 'complained' THEN 'email_complaint'
                                                       ELSE 'email_bounce' END AS reason) k
         WHERE e.provider_message_id = d.provider_message_id
           AND (e.event_type IN ('complained', 'suppressed')
                OR (e.event_type = 'bounced'
                    AND (lower(e.reason_type) = 'permanent' OR lower(e.reason_subtype) = 'suppressed')))
         ORDER BY k.reason, e.occurred_at, e.provider_event_id
  ) b
 WHERE d.id = $1 AND d.org_id = $2 AND d.channel = 'email'
   AND COALESCE(btrim(d.payload->>'to'), '') <> ''
   -- Already blocked for this reason, or blocked once before by this message.
   AND NOT EXISTS (
        SELECT 1 FROM trakrf.notification_suppressions s
         WHERE s.org_id = d.org_id AND s.channel = 'email' AND s.reason = b.reason
           AND ((s.cleared_at IS NULL AND lower(s.address) = lower(btrim(d.payload->>'to')))
                OR EXISTS (SELECT 1 FROM trakrf.email_callback_events c
                            WHERE c.provider = s.email_provider
                              AND c.provider_event_id = s.email_provider_event_id
                              AND c.provider_message_id = d.provider_message_id)))
ON CONFLICT DO NOTHING`

// outcomeDelivery is an email delivery that has an outcome, and its org:
// callbacks carry no org of their own.
type outcomeDelivery struct{ OrgID, ID int64 }

// applyEmailOutcomeTx records the provider's outcome on every delivery of
// messageID and returns those that have one, for blockEmailAddresses.
func applyEmailOutcomeTx(ctx context.Context, tx pgx.Tx, messageID string) ([]outcomeDelivery, error) {
	rows, err := tx.Query(ctx, `SELECT delivery_org_id, delivery_row_id FROM trakrf.apply_email_delivery_outcome($1)`, messageID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[outcomeDelivery])
}

// blockEmailAddresses blocks the address of each delivery whose outcome calls
// for it. Call it after the outcome is committed: each block has its own
// transaction, so a failure never undoes what is already recorded. Safe to
// repeat.
func (s *Storage) blockEmailAddresses(ctx context.Context, deliveries []outcomeDelivery) error {
	var errs []error
	for _, d := range deliveries {
		if err := s.WithOrgTx(ctx, int(d.OrgID), func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, blockEmailAddressSQL, d.ID, d.OrgID)
			return err
		}); err != nil {
			errs = append(errs, fmt.Errorf("block email address: %w", err))
		}
	}
	return errors.Join(errs...)
}
