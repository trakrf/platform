package storage

import (
	"context"
	"fmt"
	"strconv"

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

// applyEmailOutcomeTx records the provider's outcome on every delivery of
// messageID and blocks the address where the outcome calls for it. Callbacks
// carry no org, so each delivery's org is set for its insert; the caller's
// org context, if any, is restored afterwards.
func applyEmailOutcomeTx(ctx context.Context, tx pgx.Tx, messageID string) error {
	rows, err := tx.Query(ctx, `SELECT delivery_org_id, delivery_row_id FROM trakrf.apply_email_delivery_outcome($1)`, messageID)
	if err != nil {
		return err
	}
	type delivery struct{ OrgID, ID int64 }
	deliveries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[delivery])
	if err != nil || len(deliveries) == 0 {
		return err
	}
	var callerOrg string
	if err = tx.QueryRow(ctx, `SELECT COALESCE(current_setting('app.current_org_id', true), '')`).Scan(&callerOrg); err != nil {
		return err
	}
	for _, d := range deliveries {
		if _, err = tx.Exec(ctx, `SELECT set_config('app.current_org_id', $1, true)`, strconv.FormatInt(d.OrgID, 10)); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, blockEmailAddressSQL, d.ID, d.OrgID); err != nil {
			return fmt.Errorf("block email address: %w", err)
		}
	}
	_, err = tx.Exec(ctx, `SELECT set_config('app.current_org_id', $1, true)`, callerOrg)
	return err
}
