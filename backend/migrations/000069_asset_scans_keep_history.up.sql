-- Asset location history is kept indefinitely. 000008 gave asset_scans a
-- 365-day retention policy, so a customer's history would have started to
-- disappear a year after their first scan. Nobody asked for that. Minute
-- granularity (ADR 0005) bounds growth per asset, so the table is kept whole
-- until storage cost makes retention worth deciding on again.
--
-- Not compressed: Timescale refuses columnstore on a table with row security
-- ("columnstore cannot be used on table with row security", 2.26.4), and
-- asset_scans keeps its RLS. The asset_scan_latest continuous aggregate already
-- has no retention (000028) and is unchanged.
--
-- remove_retention_policy does not lock asset_scans; it locks the job's row in
-- _timescaledb_internal.bgw_job_stat, which the retention job holds while it
-- runs. The timeout keeps this from waiting on that job without limit; on a
-- lock timeout the migrator puts the ledger back and the next run retries.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

SELECT remove_retention_policy('asset_scans', if_exists => true);

COMMENT ON TABLE asset_scans IS
    'TimescaleDB hypertable for derived asset scan events (business-level data). One row per asset per minute. Kept indefinitely: no retention, never compressed (RLS).';
