-- The old CHECK cannot hold 'suppressed' events, so they are removed;
-- suppressions that point at them keep their row and lose only the link
-- (ON DELETE SET NULL, 000053).
SET search_path = trakrf, public;

DELETE FROM email_callback_events WHERE event_type = 'suppressed';

ALTER TABLE email_callback_events
    DROP CONSTRAINT IF EXISTS email_callback_events_reason_check,
    DROP COLUMN IF EXISTS reason_subtype,
    DROP COLUMN IF EXISTS reason_type,
    DROP CONSTRAINT IF EXISTS email_callback_events_event_type_check;
ALTER TABLE email_callback_events
    ADD CONSTRAINT email_callback_events_event_type_check
        CHECK (event_type IN ('delivered', 'failed', 'bounced', 'complained'));
