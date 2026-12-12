-- output_drives becomes a hypertable with a 30-day retention, its FKs tie the
-- org, and a presence retry that delivers an alarm gets its own cause.
--
-- Retention: presence refreshes are recorded only when their result changes or
-- a failure lasts, but the table still grows with every fire. 7-day chunks,
-- 30-day retention, dropped by trakrf.drop_old_output_drives (below).
-- No compression: Timescale does not enforce RLS on compressed chunks
-- (timescaledb#7830; see 000030 and 000037), and this table keeps its RLS.
-- RLS also disables OrderedAppend, so a latest-N read scans every chunk;
-- 7-day chunks keep that to about five.
--
-- alarm_event_id is ON DELETE SET NULL, naming only that column, so a future
-- alarm_events retention is never blocked by drive rows and org_id stays set.
-- A NULL already means the alarm row is unknown. Drive rows expire before
-- alarm rows: past 30 days, an alarm's delivery is unknown, not undelivered.
--
-- The FKs are composite on org_id, as in 000054, so a row can never name
-- another org's device or alarm, even when written past RLS.
--
-- cause alarm_retry: a presence output's re-ON sent while its own ON for the
-- fire has not landed. It carries the fire's alarm id, so an output that gets
-- the alarm on a retry names the fire; other outputs of the fire may have
-- delivered already.
SET search_path = trakrf, public;

-- A lock this cannot get in 5 s fails the migration instead of queueing every
-- alarm insert behind it. The file is one transaction, so nothing is left
-- behind, and the migrator puts the ledger back so the next run retries.
--
-- All three tables are locked up front, output_drives first as an insert into
-- it does: locking it after the others deadlocks with a drive being recorded.
SET LOCAL lock_timeout = '5s';
LOCK TABLE output_drives, output_devices, alarm_events IN ACCESS EXCLUSIVE MODE;

-- Idempotent (CONVENTIONS.md): each constraint step checks the catalog first.
-- The output_drives ALTER is one statement, so one check covers it.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'output_devices_org_id_id_key'
                   AND conrelid = 'trakrf.output_devices'::regclass) THEN
        ALTER TABLE output_devices ADD CONSTRAINT output_devices_org_id_id_key UNIQUE (org_id, id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_events_org_id_id_key'
                   AND conrelid = 'trakrf.alarm_events'::regclass) THEN
        ALTER TABLE alarm_events ADD CONSTRAINT alarm_events_org_id_id_key UNIQUE (org_id, id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'output_drives_output_device_fkey'
                   AND conrelid = 'trakrf.output_drives'::regclass) THEN
        ALTER TABLE output_drives
            DROP CONSTRAINT output_drives_output_device_id_fkey,
            DROP CONSTRAINT output_drives_alarm_event_id_fkey,
            DROP CONSTRAINT output_drives_pkey,
            ADD PRIMARY KEY (driven_at, id),
            ADD CONSTRAINT output_drives_output_device_fkey
                FOREIGN KEY (org_id, output_device_id) REFERENCES output_devices (org_id, id),
            ADD CONSTRAINT output_drives_alarm_event_fkey
                FOREIGN KEY (org_id, alarm_event_id) REFERENCES alarm_events (org_id, id)
                ON DELETE SET NULL (alarm_event_id),
            DROP CONSTRAINT output_drives_cause_check,
            ADD CONSTRAINT output_drives_cause_check
                CHECK (cause IN ('alarm', 'alarm_retry', 'refresh', 'age_out', 'test', 'reset', 'delete')),
            DROP CONSTRAINT output_drives_alarm_only_for_alarm_cause,
            ADD CONSTRAINT output_drives_alarm_only_for_alarm_cause
                CHECK (alarm_event_id IS NULL OR cause IN ('alarm', 'alarm_retry'));
    END IF;
END $$;

SELECT create_hypertable('output_drives', 'driven_at',
    chunk_time_interval => INTERVAL '7 days', migrate_data => true, if_not_exists => true);

-- Not add_retention_policy: drop_chunks takes an ACCESS EXCLUSIVE lock on
-- organizations, output_devices and alarm_events, the tables the FKs name, even
-- when there is nothing to drop. The built-in policy would wait for it every
-- day without limit, with every new alarm insert queued behind it. This calls
-- drop_chunks only when a chunk has expired and gives up on a lock after 1 s;
-- the job scheduler then tries again.
CREATE OR REPLACE PROCEDURE trakrf.drop_old_output_drives(job_id INT, config JSONB)
LANGUAGE plpgsql
SET search_path = trakrf, public
SET lock_timeout = '1s'
AS $$
BEGIN
    IF EXISTS (SELECT FROM show_chunks('trakrf.output_drives', older_than => INTERVAL '30 days')) THEN
        PERFORM drop_chunks('trakrf.output_drives', INTERVAL '30 days');
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM timescaledb_information.jobs
                   WHERE proc_schema = 'trakrf' AND proc_name = 'drop_old_output_drives') THEN
        PERFORM alter_job(add_job('trakrf.drop_old_output_drives', INTERVAL '1 day'),
                          max_retries => -1, retry_period => INTERVAL '5 minutes');
    END IF;
END $$;

COMMENT ON TABLE output_drives IS
    'One row per output-device drive and its result: the delivery record for alarm_events. Hypertable on driven_at, 30-day retention, never compressed (RLS). A presence refresh is recorded only when its result changes, or every 5 minutes while it keeps failing.';
COMMENT ON COLUMN output_drives.cause IS
    'alarm = a fire''s ON; alarm_retry = a presence output''s re-ON while its own ON for the fire has not landed; refresh = a held presence output''s re-ON, recorded only when its result changes or every 5 minutes while it keeps failing; age_out, test, reset, delete = the OFF (or test ON) of that action.';
