-- Two fixes to apply_email_delivery_outcome from 000065, which preview has
-- already applied, so they come as a new migration instead of an edit.
--
-- 1. A soft bounce (Resend's bounce type 'Transient': mailbox full, server
--    busy) is no longer an outcome. The receiving side retries and the email
--    usually arrives, and 'delivered' never clears an outcome, so counting it
--    marked delivered alerts as not delivered for good. Bounces with no type,
--    stored before types were kept, still count. This matches the address
--    block, which also ignores soft bounces.
--
-- 2. EXECUTE is no longer granted to PUBLIC. The function is SECURITY DEFINER
--    and writes notification_deliveries across every org, so a read-only or
--    reporting role must not be able to call it. The app role keeps EXECUTE
--    through the default privileges the database setup grants it.
SET search_path = trakrf, public;

CREATE OR REPLACE FUNCTION trakrf.apply_email_delivery_outcome(p_message_id text)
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
          AND NOT (e.event_type = 'bounced' AND lower(e.reason_type) IS NOT DISTINCT FROM 'transient')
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

REVOKE ALL ON FUNCTION trakrf.apply_email_delivery_outcome(text) FROM PUBLIC;

-- Clear outcomes the earlier version took from a soft bounce, then recompute
-- those messages so another negative event, if any, decides instead.
UPDATE notification_deliveries d
   SET outcome = NULL, outcome_at = NULL, outcome_provider = NULL, outcome_provider_event_id = NULL
  FROM email_callback_events e
 WHERE d.outcome = 'bounced'
   AND e.provider = d.outcome_provider
   AND e.provider_event_id = d.outcome_provider_event_id
   AND lower(e.reason_type) = 'transient';

SELECT trakrf.apply_email_delivery_outcome(m.provider_message_id)
  FROM (SELECT DISTINCT provider_message_id FROM email_callback_events
         WHERE event_type = 'bounced' AND lower(reason_type) = 'transient') m;
