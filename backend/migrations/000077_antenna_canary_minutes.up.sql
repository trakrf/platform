-- One row per antenna, tag and minute in which a tag that belongs to a location
-- was read. When that location is the antenna's own, the tag is the
-- antenna's canary: it is fixed in the antenna's field, so its reads show that
-- the whole read path works. When it is another location, the antenna's mapping
-- or the tag is wrong.
--
-- No location is stored. Canary or mismatch is decided when the row is read, from
-- where the tag and the antenna belong at that time, so correcting either one,
-- or removing the tag, takes effect at once.
--
-- Minutes, not reads: one canary is about 2 reads/s. The raw message is already
-- in tag_scans.
--
-- No foreign keys. drop_chunks takes an ACCESS EXCLUSIVE lock on every table a
-- hypertable's FKs name (see 000068), and ingest reads scan_points and tags on
-- every message. Rows are written only from ids resolved in the same
-- transaction, and those tables are soft-deleted.
--
-- Not compressed: Timescale does not enforce RLS on compressed chunks.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS antenna_canary_minutes (
    bucket        TIMESTAMPTZ NOT NULL,
    org_id        BIGINT      NOT NULL,
    scan_point_id BIGINT      NOT NULL,
    tag_id        BIGINT      NOT NULL,
    last_seen_at  TIMESTAMPTZ NOT NULL,
    read_count    INT         NOT NULL CHECK (read_count > 0),
    rssi_count    INT         NOT NULL CHECK (rssi_count >= 0),
    rssi_sum      BIGINT      NOT NULL,
    rssi_min      INT,
    rssi_max      INT,
    last_rssi     INT,
    PRIMARY KEY (org_id, scan_point_id, tag_id, bucket)
);
SELECT create_hypertable('antenna_canary_minutes', 'bucket',
                         chunk_time_interval => INTERVAL '7 days', if_not_exists => TRUE);
SELECT add_retention_policy('antenna_canary_minutes', INTERVAL '90 days', if_not_exists => TRUE);

ALTER TABLE antenna_canary_minutes ENABLE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS org_isolation_antenna_canary_minutes ON antenna_canary_minutes;
CREATE POLICY org_isolation_antenna_canary_minutes ON antenna_canary_minutes
    USING (org_id = current_setting('app.current_org_id')::BIGINT);

COMMENT ON TABLE antenna_canary_minutes IS
    'Reads of location tags, summed per antenna, tag and minute. Hypertable on bucket, 90-day retention, never compressed (RLS).';
COMMENT ON COLUMN antenna_canary_minutes.rssi_count IS
    'Reads that carried an RSSI; the average is rssi_sum / rssi_count. The rssi columns are NULL when this is 0.';

-- Ingest looks up a location's tag for each read, as idx_tags_normalized_value
-- does for asset tags.
CREATE INDEX IF NOT EXISTS idx_tags_normalized_value_location ON tags (org_id, normalized_value)
    WHERE location_id IS NOT NULL AND deleted_at IS NULL;
