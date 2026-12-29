-- In-app notifications: a delivery can target an org member instead of a
-- contact, and records when that member viewed it.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

ALTER TABLE notification_deliveries
    ADD COLUMN IF NOT EXISTS user_id   BIGINT,
    ADD COLUMN IF NOT EXISTS viewed_at TIMESTAMPTZ;

-- user_id is a plain key to users, with no cascade: an in-app row is part of
-- the delivery audit trail and outlives the member's removal from the org.
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'notification_deliveries_user_fk') THEN
        ALTER TABLE notification_deliveries
            ADD CONSTRAINT notification_deliveries_user_fk
            FOREIGN KEY (user_id) REFERENCES users(id);
    END IF;
END $$;

-- The member must belong to the delivery's org when the row is written. A
-- foreign key to org_users would enforce that too, but would also forbid
-- removing a member who has in-app rows, or delete those rows with them; this
-- checks only on insert and when org_id or user_id change. org_users has no
-- row level security, so the function runs as its caller. It raises 23503 so
-- callers see the same error as a foreign key violation.
--
-- A BEFORE INSERT trigger runs before ON CONFLICT looks for a duplicate. An
-- insert whose (org_id, delivery_id) already exists, the unique key that
-- re-enqueueing conflicts on, is let through unchecked so ON CONFLICT DO
-- NOTHING skips it: re-enqueueing an event after a member left must not fail
-- the batch it is part of.
CREATE OR REPLACE FUNCTION trakrf.check_notification_delivery_member()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = trakrf, public
AS $$
BEGIN
    IF TG_OP = 'INSERT' AND EXISTS (
        SELECT 1 FROM trakrf.notification_deliveries
        WHERE org_id = NEW.org_id AND delivery_id = NEW.delivery_id
    ) THEN
        RETURN NEW;
    END IF;
    IF NEW.user_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM trakrf.org_users
        WHERE org_id = NEW.org_id AND user_id = NEW.user_id AND deleted_at IS NULL
        -- Hold the membership until this insert commits, so a concurrent
        -- removal (delete, or soft delete via deleted_at) waits for it.
        FOR SHARE
    ) THEN
        RAISE EXCEPTION 'user % is not a member of organization %', NEW.user_id, NEW.org_id
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS check_notification_delivery_member ON notification_deliveries;
CREATE TRIGGER check_notification_delivery_member
    BEFORE INSERT OR UPDATE OF org_id, user_id ON notification_deliveries
    FOR EACH ROW EXECUTE FUNCTION trakrf.check_notification_delivery_member();

-- Widen the channel list. The inline CHECK from 000044 has the default name.
DO $$ BEGIN
    ALTER TABLE notification_deliveries DROP CONSTRAINT IF EXISTS notification_deliveries_channel_check;
    ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_channel_check
        CHECK (channel IN ('email', 'sms', 'in_app'));
END $$;

-- An in-app row targets exactly one member and no contact. Email/SMS rows
-- never target a member; their recipient_id may be NULL on rows written
-- before routing was recorded.
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'notification_deliveries_target_check') THEN
        ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_target_check CHECK (
            (channel = 'in_app' AND user_id IS NOT NULL AND recipient_id IS NULL)
            OR (channel <> 'in_app' AND user_id IS NULL));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'notification_deliveries_viewed_check') THEN
        ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_viewed_check
            CHECK (viewed_at IS NULL OR channel = 'in_app');
    END IF;
END $$;

-- A member's inbox, newest first, and their unread count.
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_inbox
    ON notification_deliveries (org_id, user_id, finalized_at DESC, id DESC)
    WHERE channel = 'in_app' AND state = 'delivered';
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_inbox_unread
    ON notification_deliveries (org_id, user_id)
    WHERE channel = 'in_app' AND state = 'delivered' AND viewed_at IS NULL;

COMMENT ON COLUMN notification_deliveries.user_id IS
    'The org member an in_app delivery is for; a member of org_id when written. NULL for email and SMS';
COMMENT ON COLUMN notification_deliveries.viewed_at IS
    'When the member opened this in_app alert; NULL means unread';
