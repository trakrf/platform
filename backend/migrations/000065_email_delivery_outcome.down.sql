SET search_path = trakrf, public;

DROP FUNCTION IF EXISTS trakrf.apply_email_delivery_outcome(text);
DROP INDEX IF EXISTS email_callback_events_message_only_idx;
DROP INDEX IF EXISTS idx_notification_deliveries_outcome_callback;
DROP INDEX IF EXISTS idx_notification_deliveries_provider_message;
ALTER TABLE notification_deliveries
    DROP CONSTRAINT IF EXISTS notification_deliveries_outcome_callback_fkey,
    DROP CONSTRAINT IF EXISTS notification_deliveries_outcome_check,
    DROP COLUMN IF EXISTS outcome_provider_event_id,
    DROP COLUMN IF EXISTS outcome_provider,
    DROP COLUMN IF EXISTS outcome_at,
    DROP COLUMN IF EXISTS outcome;
