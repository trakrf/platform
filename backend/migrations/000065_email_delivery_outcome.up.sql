-- Record on each email delivery what Resend reported after accepting it:
-- bounced, complained (marked as spam), suppressed (refused because the
-- address is on its suppression list) or failed. state keeps meaning
-- "accepted by the provider"; outcome says the email did not arrive.
--
-- apply_email_delivery_outcome(message_id) recomputes the outcome from every
-- stored callback for that message, so repeats and out-of-order events give
-- the same answer: the highest-ranked negative event wins (complained >
-- bounced > suppressed > failed, then the earliest), and 'delivered' never
-- clears an outcome. It is called by both writers, in their transactions:
-- the callback consumer after storing an event, and the outbox worker after
-- storing the provider's message id, since a callback can arrive first. A
-- per-message advisory lock taken before reading makes the later of the two
-- see the other's committed row.
--
-- SECURITY DEFINER: callbacks carry no org, so the consumer cannot set org
-- context; the function only matches by message id and writes derived data.
SET search_path = trakrf, public;

ALTER TABLE notification_deliveries
    ADD COLUMN IF NOT EXISTS outcome TEXT,
    ADD COLUMN IF NOT EXISTS outcome_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS outcome_provider TEXT,
    ADD COLUMN IF NOT EXISTS outcome_provider_event_id TEXT;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'notification_deliveries_outcome_check'
                     AND conrelid = 'trakrf.notification_deliveries'::regclass) THEN
        ALTER TABLE notification_deliveries
            ADD CONSTRAINT notification_deliveries_outcome_check
                CHECK ((outcome IS NULL OR outcome IN ('bounced', 'complained', 'suppressed', 'failed'))
                   AND ((outcome IS NULL) = (outcome_at IS NULL))
                   AND (outcome_provider_event_id IS NULL OR (outcome IS NOT NULL AND channel = 'email')));
    END IF;
    -- ON DELETE SET NULL: clearing old callbacks keeps the outcome, only its link goes.
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'notification_deliveries_outcome_callback_fkey'
                     AND conrelid = 'trakrf.notification_deliveries'::regclass) THEN
        ALTER TABLE notification_deliveries
            ADD CONSTRAINT notification_deliveries_outcome_callback_fkey
                FOREIGN KEY (outcome_provider, outcome_provider_event_id)
                REFERENCES email_callback_events(provider, provider_event_id)
                MATCH FULL ON DELETE SET NULL;
    END IF;
END
$$;

CREATE INDEX IF NOT EXISTS idx_notification_deliveries_provider_message
    ON notification_deliveries (provider_message_id) WHERE provider_message_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_outcome_callback
    ON notification_deliveries (outcome_provider, outcome_provider_event_id)
    WHERE outcome_provider_event_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS email_callback_events_message_only_idx
    ON email_callback_events (provider_message_id);

-- Returns every email delivery for the message that has an outcome, changed
-- now or earlier, so a caller can act on it again when an event is replayed.
DROP FUNCTION IF EXISTS trakrf.apply_email_delivery_outcome(text);
CREATE FUNCTION trakrf.apply_email_delivery_outcome(p_message_id text)
RETURNS TABLE (delivery_org_id bigint, delivery_row_id bigint)
LANGUAGE plpgsql
VOLATILE
SECURITY DEFINER
SET search_path = trakrf, public
AS $$
BEGIN
    IF p_message_id IS NULL OR btrim(p_message_id) = '' THEN
        RETURN;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('email_delivery_outcome:' || p_message_id, 0));
    WITH winner AS (
        SELECT e.provider, e.provider_event_id, e.event_type, e.occurred_at
        FROM email_callback_events e
        WHERE e.provider_message_id = p_message_id
          AND e.event_type IN ('complained', 'bounced', 'suppressed', 'failed')
        ORDER BY CASE e.event_type
                     WHEN 'complained' THEN 4 WHEN 'bounced' THEN 3
                     WHEN 'suppressed' THEN 2 ELSE 1 END DESC,
                 e.occurred_at, e.provider, e.provider_event_id
        LIMIT 1
    )
    UPDATE notification_deliveries d
       SET outcome = w.event_type, outcome_at = w.occurred_at,
           outcome_provider = w.provider, outcome_provider_event_id = w.provider_event_id
      FROM winner w
     WHERE d.channel = 'email'
       AND d.provider_message_id = p_message_id
       AND (d.outcome IS DISTINCT FROM w.event_type
            OR d.outcome_provider IS DISTINCT FROM w.provider
            OR d.outcome_provider_event_id IS DISTINCT FROM w.provider_event_id);
    RETURN QUERY
        SELECT d.org_id, d.id FROM notification_deliveries d
         WHERE d.channel = 'email' AND d.provider_message_id = p_message_id
           AND d.outcome IS NOT NULL
         ORDER BY d.id;
END
$$;

COMMENT ON FUNCTION trakrf.apply_email_delivery_outcome(text) IS
    'Sets notification_deliveries.outcome for one provider message id from its stored email callbacks and returns the deliveries that have one. Idempotent and order-independent. SECURITY DEFINER because callbacks have no org context.';

REVOKE ALL ON FUNCTION trakrf.apply_email_delivery_outcome(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION trakrf.apply_email_delivery_outcome(text) TO PUBLIC;

COMMENT ON COLUMN notification_deliveries.outcome IS
    'What the provider reported after accepting an email: bounced, complained, suppressed or failed. NULL when nothing went wrong (yet).';
COMMENT ON COLUMN notification_deliveries.outcome_provider_event_id IS
    'Email callback that decided the outcome, with outcome_provider';

-- Backfill from callbacks stored before this migration.
SELECT trakrf.apply_email_delivery_outcome(m.provider_message_id)
  FROM (SELECT DISTINCT provider_message_id FROM email_callback_events
         WHERE event_type IN ('complained', 'bounced', 'suppressed', 'failed')) m;
