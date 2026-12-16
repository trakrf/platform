-- Back to 000008's posture: a 365-day retention policy on asset_scans.
-- Destructive once it runs: the job's next run drops every chunk older than
-- 365 days, and rows dropped that way cannot be brought back.
SET search_path = trakrf, public;
SET LOCAL lock_timeout = '5s';

SELECT add_retention_policy('asset_scans', INTERVAL '365 days', if_not_exists => true);

COMMENT ON TABLE asset_scans IS 'TimescaleDB hypertable for derived asset scan events (business-level data)';
