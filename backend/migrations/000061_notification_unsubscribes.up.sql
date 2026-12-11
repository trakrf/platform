-- People can unsubscribe themselves from alert emails, for one asset or for
-- every asset in the org.

SET search_path = trakrf, public;

ALTER TABLE notification_suppressions
    ADD COLUMN asset_id BIGINT REFERENCES assets(id);

ALTER TABLE notification_suppressions
    DROP CONSTRAINT notification_suppressions_reason_check,
    ADD CONSTRAINT notification_suppressions_reason_check
        CHECK (reason IN ('sms_stop', 'email_bounce', 'email_complaint', 'manual', 'email_unsubscribe'));

-- One live opt-out per address, channel, scope and reason. Reason is part of
-- it so that lifting a bounce never lifts the person's own unsubscribe.
DROP INDEX notification_suppressions_active_unique;
CREATE UNIQUE INDEX notification_suppressions_active_unique
    ON notification_suppressions(org_id, channel, lower(address), reason, asset_id)
    NULLS NOT DISTINCT
    WHERE cleared_at IS NULL;

COMMENT ON COLUMN notification_suppressions.asset_id IS
    'The one asset this opt-out covers; NULL covers every asset in the org';
