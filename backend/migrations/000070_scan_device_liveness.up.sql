-- When a reader first sent a heartbeat. NULL until it does; only set once.
-- The lock timeout keeps this from queueing every later query on scan_devices
-- behind a long transaction; on a timeout the migrator retries the file.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

ALTER TABLE scan_devices ADD COLUMN IF NOT EXISTS first_heartbeat_at TIMESTAMPTZ;

-- The registry also gets the active flag, the device and org names, and the
-- first-heartbeat time for the liveness timers. An inactive device stays in the
-- list: ingest continues for it, only the timers skip it. A changed RETURNS
-- TABLE cannot use CREATE OR REPLACE, so drop the function first. Default
-- privileges give the new function the same grants as the old one.
DROP FUNCTION IF EXISTS trakrf.list_active_scan_topics();
CREATE FUNCTION trakrf.list_active_scan_topics()
RETURNS TABLE (org_id bigint, scan_device_id bigint, device_type trakrf.scan_device_type, publish_topic text,
               is_active boolean, device_name text, org_name text, first_heartbeat_at timestamptz)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = trakrf, public
AS $$
    SELECT d.org_id, d.id, d.type, d.publish_topic,
           d.is_active, d.name::text, o.name::text, d.first_heartbeat_at
    FROM trakrf.scan_devices d
    JOIN trakrf.organizations o ON o.id = d.org_id
    WHERE d.deleted_at IS NULL
      AND d.transport = 'mqtt'
      AND d.publish_topic IS NOT NULL
      AND trakrf.org_is_entitled(d.org_id);
$$;
