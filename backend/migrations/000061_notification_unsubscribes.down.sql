SET search_path = trakrf, public;

-- Keep honouring unsubscribes after a rollback. The old table cannot hold a
-- single-asset opt-out, so those become org-wide rather than being dropped.
UPDATE notification_suppressions SET reason = 'manual' WHERE reason = 'email_unsubscribe';

UPDATE notification_suppressions s SET cleared_at = now()
WHERE s.cleared_at IS NULL AND EXISTS (
    SELECT 1 FROM notification_suppressions k
    WHERE k.cleared_at IS NULL AND k.org_id = s.org_id AND k.channel = s.channel
      AND lower(k.address) = lower(s.address) AND k.id < s.id
);

DROP INDEX notification_suppressions_active_unique;
CREATE UNIQUE INDEX notification_suppressions_active_unique
    ON notification_suppressions(org_id, channel, lower(address))
    WHERE cleared_at IS NULL;

ALTER TABLE notification_suppressions
    DROP CONSTRAINT notification_suppressions_reason_check,
    ADD CONSTRAINT notification_suppressions_reason_check
        CHECK (reason IN ('sms_stop', 'email_bounce', 'email_complaint', 'manual'));

ALTER TABLE notification_suppressions DROP COLUMN asset_id;
