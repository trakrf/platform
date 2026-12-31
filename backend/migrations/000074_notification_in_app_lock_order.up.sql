-- The in-app membership check locks the org and the user before the
-- membership. RemoveMember and SoftDeleteOrganizationWithMangle lock the
-- parent row first and the membership second; left to the foreign key checks,
-- an insert locked them the other way round, so an alert written during a
-- member's removal could deadlock with it.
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
    -- Lock the parent rows before the membership, as RemoveMember and
    -- SoftDeleteOrganizationWithMangle do. Left to the foreign key checks, they
    -- would be locked after it, and a concurrent removal could deadlock.
    IF NEW.user_id IS NOT NULL THEN
        PERFORM 1 FROM trakrf.organizations WHERE id = NEW.org_id FOR KEY SHARE;
        PERFORM 1 FROM trakrf.users WHERE id = NEW.user_id FOR KEY SHARE;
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
