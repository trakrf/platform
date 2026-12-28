-- Down: remove in-app notifications. In-app rows are deleted because the
-- restored channel list cannot hold them.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

DROP TRIGGER IF EXISTS check_notification_delivery_member ON notification_deliveries;
DROP FUNCTION IF EXISTS trakrf.check_notification_delivery_member();

DROP INDEX IF EXISTS idx_notification_deliveries_inbox_unread;
DROP INDEX IF EXISTS idx_notification_deliveries_inbox;

ALTER TABLE notification_deliveries
    DROP CONSTRAINT IF EXISTS notification_deliveries_viewed_check,
    DROP CONSTRAINT IF EXISTS notification_deliveries_target_check,
    DROP CONSTRAINT IF EXISTS notification_deliveries_user_fk;

DELETE FROM notification_deliveries WHERE channel = 'in_app';

ALTER TABLE notification_deliveries DROP CONSTRAINT IF EXISTS notification_deliveries_channel_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_channel_check
    CHECK (channel IN ('email', 'sms'));

ALTER TABLE notification_deliveries
    DROP COLUMN IF EXISTS viewed_at,
    DROP COLUMN IF EXISTS user_id;
