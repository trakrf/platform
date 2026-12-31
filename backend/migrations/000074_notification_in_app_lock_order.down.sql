-- Restores the membership check as 000073 wrote it.
SET search_path = trakrf, public;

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
