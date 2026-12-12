-- Keep what Resend says about a bounce or a suppression, so a later step can
-- tell a hard bounce from a temporary one without re-receiving the event.
--
-- 'suppressed' is Resend's event for a send it refused because the address is
-- already on its suppression list (for example after an earlier hard bounce).
--
-- reason_type / reason_subtype hold the provider's classification strings
-- verbatim: data.bounce.type / data.bounce.subType for a bounce,
-- data.suppressed.type for a suppression. They are short enum-like labels,
-- never the free-text message, which can name the recipient. NULL when the
-- provider sent none. Values are not constrained to a known list: an
-- unexpected label must still be stored, not make the webhook fail.
SET search_path = trakrf, public;

ALTER TABLE email_callback_events
    DROP CONSTRAINT IF EXISTS email_callback_events_event_type_check;
ALTER TABLE email_callback_events
    ADD CONSTRAINT email_callback_events_event_type_check
        CHECK (event_type IN ('delivered', 'failed', 'bounced', 'complained', 'suppressed'));

ALTER TABLE email_callback_events
    ADD COLUMN IF NOT EXISTS reason_type TEXT,
    ADD COLUMN IF NOT EXISTS reason_subtype TEXT;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conname = 'email_callback_events_reason_check'
                     AND conrelid = 'trakrf.email_callback_events'::regclass) THEN
        ALTER TABLE email_callback_events
            ADD CONSTRAINT email_callback_events_reason_check
                CHECK ((reason_type IS NULL OR (btrim(reason_type) <> '' AND char_length(reason_type) <= 64))
                   AND (reason_subtype IS NULL OR (btrim(reason_subtype) <> '' AND char_length(reason_subtype) <= 64)));
    END IF;
END
$$;

COMMENT ON COLUMN email_callback_events.reason_type IS
    'Provider classification: bounce type (e.g. Permanent, Transient) or suppression type (e.g. OnAccountSuppressionList)';
COMMENT ON COLUMN email_callback_events.reason_subtype IS
    'Provider bounce subtype (e.g. General, Suppressed); NULL when none';
