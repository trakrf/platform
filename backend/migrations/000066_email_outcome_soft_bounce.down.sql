-- Restores 000065's function, which counts soft bounces. EXECUTE stays
-- revoked from PUBLIC: the app role has it through default privileges.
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
