-- Back to 000058's regular table, empty: the rows are not kept.
SET search_path = trakrf, public;

-- Same locks as the up, for the same reason: without them the DROP TABLE
-- deadlocks with alarm inserts.
SET LOCAL lock_timeout = '5s';
LOCK TABLE output_drives, output_devices, alarm_events, organizations IN ACCESS EXCLUSIVE MODE;

SELECT delete_job(job_id) FROM timescaledb_information.jobs
 WHERE proc_schema = 'trakrf' AND proc_name = 'drop_old_output_drives';
DROP PROCEDURE IF EXISTS trakrf.drop_old_output_drives(INT, JSONB);

DROP TABLE output_drives;
CREATE TABLE output_drives (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id           BIGINT      NOT NULL REFERENCES organizations(id),
    output_device_id BIGINT      NOT NULL REFERENCES output_devices(id),
    alarm_event_id   BIGINT      REFERENCES alarm_events(id),
    edge             TEXT        NOT NULL CHECK (edge IN ('on', 'off')),
    cause            TEXT        NOT NULL
        CHECK (cause IN ('alarm', 'refresh', 'age_out', 'test', 'reset', 'delete')),
    result           TEXT        NOT NULL CHECK (result IN ('ok', 'sent', 'error')),
    error            TEXT,
    latency_ms       INT         NOT NULL CHECK (latency_ms >= 0),
    driven_at        TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT output_drives_error_iff_failed CHECK ((result = 'error') = (error IS NOT NULL)),
    CONSTRAINT output_drives_alarm_only_for_alarm_cause CHECK (alarm_event_id IS NULL OR cause = 'alarm')
);

CREATE INDEX idx_output_drives_device_time ON output_drives(org_id, output_device_id, driven_at DESC);
CREATE INDEX idx_output_drives_alarm ON output_drives(alarm_event_id) WHERE alarm_event_id IS NOT NULL;

COMMENT ON TABLE output_drives IS 'One row per output-device drive and its result. The delivery record for alarm_events.';
COMMENT ON COLUMN output_drives.error IS 'Transport error text when result = error (HTTP failure, broker publish failure, device config error), capped at 1000 bytes.';
COMMENT ON COLUMN output_drives.result IS 'ok = the device answered; sent = handed to the MQTT broker, unconfirmed; error = failed.';
COMMENT ON COLUMN output_drives.latency_ms IS 'Time the drive call took, success or failure.';

ALTER TABLE output_drives ENABLE ROW LEVEL SECURITY;
CREATE POLICY org_isolation_output_drives ON output_drives
    USING (org_id = current_setting('app.current_org_id')::BIGINT);

ALTER TABLE alarm_events DROP CONSTRAINT alarm_events_org_id_id_key;
ALTER TABLE output_devices DROP CONSTRAINT output_devices_org_id_id_key;
