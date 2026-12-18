SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

-- Put the registry function back as 000049 defined it.
DROP FUNCTION IF EXISTS trakrf.list_active_scan_topics();
CREATE FUNCTION trakrf.list_active_scan_topics()
RETURNS TABLE (org_id bigint, scan_device_id bigint, device_type trakrf.scan_device_type, publish_topic text)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = trakrf, public
AS $$
    SELECT d.org_id, d.id, d.type, d.publish_topic
    FROM trakrf.scan_devices d
    WHERE d.deleted_at IS NULL
      AND d.transport = 'mqtt'
      AND d.publish_topic IS NOT NULL
      AND trakrf.org_is_entitled(d.org_id);
$$;

ALTER TABLE scan_devices DROP COLUMN IF EXISTS first_heartbeat_at;
