-- Back to 000058's regular table. A hypertable cannot be converted back, so
-- the rows are copied into a rebuilt table. alarm_retry rows become alarm,
-- the closest cause the old check allows.
SET search_path = trakrf, public;

CREATE TABLE output_drives_v58 (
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

INSERT INTO output_drives_v58
    (id, org_id, output_device_id, alarm_event_id, edge, cause, result, error, latency_ms, driven_at, created_at)
OVERRIDING SYSTEM VALUE
SELECT id, org_id, output_device_id, alarm_event_id, edge,
       CASE cause WHEN 'alarm_retry' THEN 'alarm' ELSE cause END,
       result, error, latency_ms, driven_at, created_at
  FROM output_drives;

SELECT delete_job(job_id) FROM timescaledb_information.jobs
 WHERE proc_schema = 'trakrf' AND proc_name = 'drop_old_output_drives';
DROP PROCEDURE IF EXISTS trakrf.drop_old_output_drives(INT, JSONB);

DROP TABLE output_drives;
ALTER TABLE output_drives_v58 RENAME TO output_drives;
ALTER SEQUENCE output_drives_v58_id_seq RENAME TO output_drives_id_seq;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_pkey TO output_drives_pkey;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_org_id_fkey TO output_drives_org_id_fkey;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_output_device_id_fkey TO output_drives_output_device_id_fkey;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_alarm_event_id_fkey TO output_drives_alarm_event_id_fkey;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_edge_check TO output_drives_edge_check;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_cause_check TO output_drives_cause_check;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_result_check TO output_drives_result_check;
ALTER TABLE output_drives RENAME CONSTRAINT output_drives_v58_latency_ms_check TO output_drives_latency_ms_check;
SELECT setval(pg_get_serial_sequence('output_drives', 'id'), COALESCE(max(id), 0) + 1, false) FROM output_drives;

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
