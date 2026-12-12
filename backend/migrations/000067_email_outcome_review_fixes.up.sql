-- Fixes to the email outcome from 000065 and 000066, which preview has already
-- applied, so they come as a new migration instead of an edit.
--
-- 1. A soft bounce counts again. Resend's 'Transient' (its docs also say
--    'Temporary') means the receiving server rejected this email: mailbox
--    full, too large, content refused. A delay has its own event,
--    email.delivery_delayed. Some soft bounces are sent by autoresponders, so
--    a 'delivered' event for the same message, in either order, cancels a soft
--    bounce. Nothing else is cancelled. The address block still ignores soft
--    bounces: a later email may well arrive.
--
-- 2. Every table is schema-qualified. The function runs as its owner, and
--    Postgres looks in pg_temp first for an unqualified table, so a caller
--    could have put a temp table, with its own trigger, in place of ours.
--
-- 3. A trigger computes the outcome for every stored callback. While a release
--    rolls out, the old version still stores callbacks without doing it. The
--    trigger is created before the recompute below: creating it waits for
--    running inserts and holds back new ones, so each callback is seen by one
--    or the other. The application still calls the function itself, because a
--    replayed callback inserts nothing and fires no trigger.
SET search_path = trakrf, public;

CREATE OR REPLACE FUNCTION trakrf.apply_email_delivery_outcome(p_message_id text)
RETURNS TABLE (delivery_org_id bigint, delivery_row_id bigint)
LANGUAGE plpgsql
VOLATILE
SECURITY DEFINER
SET search_path = trakrf, public
AS $$
DECLARE
    v_delivered boolean;
BEGIN
    IF p_message_id IS NULL OR btrim(p_message_id) = '' THEN
        RETURN;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('email_delivery_outcome:' || p_message_id, 0));

    v_delivered := EXISTS (
        SELECT 1 FROM trakrf.email_callback_events e
         WHERE e.provider_message_id = p_message_id AND e.event_type = 'delivered');

    -- An outcome is cleared only when the soft bounce behind it is cancelled.
    -- Otherwise it stays, even after its callback row has been deleted.
    IF v_delivered THEN
        UPDATE trakrf.notification_deliveries d
           SET outcome = NULL, outcome_at = NULL,
               outcome_provider = NULL, outcome_provider_event_id = NULL
          FROM trakrf.email_callback_events e
         WHERE d.channel = 'email'
           AND d.provider_message_id = p_message_id
           AND e.provider = d.outcome_provider
           AND e.provider_event_id = d.outcome_provider_event_id
           AND e.event_type = 'bounced'
           AND lower(e.reason_type) IN ('transient', 'temporary');
    END IF;

    WITH winner AS (
        SELECT e.provider, e.provider_event_id, e.event_type, e.occurred_at
        FROM trakrf.email_callback_events e
        WHERE e.provider_message_id = p_message_id
          AND e.event_type IN ('complained', 'bounced', 'suppressed', 'failed')
          AND NOT (v_delivered AND e.event_type = 'bounced'
                   AND COALESCE(lower(e.reason_type), '') IN ('transient', 'temporary'))
        ORDER BY CASE e.event_type
                     WHEN 'complained' THEN 4 WHEN 'bounced' THEN 3
                     WHEN 'suppressed' THEN 2 ELSE 1 END DESC,
                 e.occurred_at, e.provider, e.provider_event_id
        LIMIT 1
    )
    UPDATE trakrf.notification_deliveries d
       SET outcome = w.event_type, outcome_at = w.occurred_at,
           outcome_provider = w.provider, outcome_provider_event_id = w.provider_event_id
      FROM winner w
     WHERE d.channel = 'email'
       AND d.provider_message_id = p_message_id
       AND (d.outcome IS DISTINCT FROM w.event_type
            OR d.outcome_provider IS DISTINCT FROM w.provider
            OR d.outcome_provider_event_id IS DISTINCT FROM w.provider_event_id);
    RETURN QUERY
        SELECT d.org_id, d.id FROM trakrf.notification_deliveries d
         WHERE d.channel = 'email' AND d.provider_message_id = p_message_id
           AND d.outcome IS NOT NULL
         ORDER BY d.id;
END
$$;

REVOKE ALL ON FUNCTION trakrf.apply_email_delivery_outcome(text) FROM PUBLIC;

COMMENT ON COLUMN trakrf.notification_deliveries.outcome IS
    'What the provider reported after accepting an email: bounced, suppressed or failed (it did not arrive), or complained (it arrived and was marked as spam). NULL when nothing went wrong (yet).';

-- SECURITY DEFINER so storing a callback needs no right to run the function above.
CREATE OR REPLACE FUNCTION trakrf.apply_email_callback_outcome()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = trakrf, public
AS $$
BEGIN
    PERFORM trakrf.apply_email_delivery_outcome(NEW.provider_message_id);
    RETURN NULL;
END
$$;

REVOKE ALL ON FUNCTION trakrf.apply_email_callback_outcome() FROM PUBLIC;

DROP TRIGGER IF EXISTS email_callback_events_apply_outcome ON trakrf.email_callback_events;
CREATE TRIGGER email_callback_events_apply_outcome
    AFTER INSERT ON trakrf.email_callback_events
    FOR EACH ROW EXECUTE FUNCTION trakrf.apply_email_callback_outcome();

-- Recompute every stored message, in a fixed order so locks are always taken
-- the same way round.
SELECT trakrf.apply_email_delivery_outcome(m.provider_message_id)
  FROM (SELECT DISTINCT provider_message_id FROM trakrf.email_callback_events
         WHERE event_type IN ('complained', 'bounced', 'suppressed', 'failed')
         ORDER BY provider_message_id) m;
