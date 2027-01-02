-- Makes a restored copy of prod's database safe to run on stage: it turns off
-- customers' alerts, webhooks and equipment, removes their API keys, sessions,
-- invitations, reset links and broker logins, and makes their email addresses
-- and phone numbers undeliverable. It does not anonymize: names and password
-- hashes stay, and a user's original email can still be read from the changed one.
--
-- To sign in on stage, add .invalid to your email: you@example.com.invalid.
-- The password is the one from prod. In the rare case that the new address is
-- taken or too long, the user gets <user id>@redacted.invalid instead.
--
-- Stage must still never get email or SMS keys. An address or number entered
-- after this runs is not changed.
--
-- Run it with psql as the role that owns the tables (trakrf-migrate), after the
-- restore and before the backend or the broker's login sync can read it:
--
--     psql -X -d "$STAGE_URL" -v target=trakrf-db-stage -f make_safe.sql
--
-- Start the backend only if psql exits 0 AND the last line is
-- "stage copy is safe". A script that was cut short or empty also exits 0.
--
-- `target` must be one of the names allowed below and match the server's own
-- cluster_name, which CNPG sets to the Cluster's name. The database is called
-- `trakrf` in every environment, so its name proves nothing. `local` means a
-- server with no cluster_name, such as the dev container.

\set ON_ERROR_STOP on
\if :{?target}
\else
  \set target ''
\endif

BEGIN;

-- Fail instead of quietly skipping rows if this role is subject to RLS.
SET LOCAL row_security = off;

SELECT set_config('stage_copy.target', :'target', true) \g /dev/null

DO $$
DECLARE
    target  text := current_setting('stage_copy.target');
    server  text := coalesce(nullif(current_setting('cluster_name'), ''), 'local');
    unknown text;
BEGIN
    IF target NOT IN ('trakrf-db-stage', 'local') THEN
        RAISE EXCEPTION 'refusing: target "%" is not a stage database', target
            USING HINT = 'Pass -v target=trakrf-db-stage';
    END IF;
    IF target <> server THEN
        RAISE EXCEPTION 'refusing: target is "%" but this server is "%"', target, server;
    END IF;

    -- A new table goes in one of these two lists. "Needs cleanup" means its rows
    -- can reach the outside world or let someone in; clean it below as well.
    SELECT string_agg(format('%I.%I', n.nspname, c.relname), ', ' ORDER BY n.nspname, c.relname)
      INTO unknown
      FROM pg_class c
      JOIN pg_namespace n ON n.oid = c.relnamespace
     WHERE c.relkind IN ('r', 'p', 'f')
       AND n.nspname !~ '^pg_'
       -- _timescaledb_internal holds the chunks of hypertables checked by name.
       AND n.nspname NOT IN ('information_schema', '_timescaledb_internal')
       AND NOT EXISTS (SELECT 1 FROM pg_depend d
                        WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
       AND NOT (n.nspname = 'trakrf' AND c.relname = ANY (ARRAY[
           -- needs cleanup
           'api_keys', 'asset_notification_recipients', 'mqtt_login_rules', 'mqtt_logins',
           'notification_recipients', 'org_invitations', 'output_devices',
           'password_reset_tokens', 'refresh_tokens', 'river_job', 'users', 'webhooks',
           -- safe
           'alarm_events', 'antenna_canary_minutes', 'asset_scans', 'assets',
           'bulk_import_jobs', 'capabilities', 'email_callback_events', 'kit_members',
           'kit_verifications', 'kits', 'location_changes', 'location_map_pins',
           'location_maps', 'locations', 'muster_event_entries', 'muster_events',
           'notification_deliveries', 'notification_events',
           'notification_suppressions', 'org_capabilities', 'org_users', 'organizations',
           'output_drives', 'partners', 'river_leader', 'river_notification', 'river_queue',
           'scan_devices', 'scan_points', 'schema_migration_files', 'schema_migrations',
           'sms_callback_events', 'subscription_notices', 'subscription_plans',
           'subscriptions', 'tag_scans', 'tags'
       ]));
    IF unknown IS NOT NULL THEN
        RAISE EXCEPTION 'refusing: unknown table(s) %', unknown
            USING HINT = 'List each one in make_safe.sql as safe or needs cleanup.';
    END IF;
END
$$;

-- One statement and no CASCADE: a new table that references one of these makes
-- it fail instead of being emptied too.
TRUNCATE trakrf.api_keys, trakrf.refresh_tokens, trakrf.org_invitations,
         trakrf.password_reset_tokens, trakrf.webhooks, trakrf.river_job;

-- The broker's logins exist only from migration 75, and a copy must not carry
-- another environment's. No CASCADE here either.
DO $$
BEGIN
    IF to_regclass('trakrf.mqtt_logins') IS NOT NULL THEN
        TRUNCATE trakrf.mqtt_login_rules, trakrf.mqtt_logins;
    END IF;
END
$$;

UPDATE trakrf.asset_notification_recipients SET is_active = false;

-- .invalid never resolves (RFC 2606) and no country has the code 999, so nothing
-- can be delivered even if stage is given keys. Values built from the row's id
-- always fit and never collide, whatever format the original was in.
UPDATE trakrf.notification_recipients SET
    is_active = false,
    email = CASE WHEN email IS NOT NULL THEN id || '@redacted.invalid' END,
    phone = CASE WHEN phone IS NOT NULL THEN '+999' || id END;
-- Users sign in with their email, so it stays readable where it can. The first
-- CASE branch keeps a second run from changing it again; 247 leaves room for
-- .invalid in varchar(255).
UPDATE trakrf.users u SET
    email = CASE
        WHEN email LIKE '%.invalid' THEN email
        WHEN length(email) > 247
          OR EXISTS (SELECT 1 FROM trakrf.users o WHERE o.email = u.email || '.invalid')
        THEN id || '@redacted.invalid'
        ELSE email || '.invalid' END,
    phone = CASE WHEN phone IS NOT NULL THEN '+999' || id END;

-- The address goes too: the "test" action drives a device even when it is inactive.
UPDATE trakrf.output_devices SET is_active = false, base_url = '';

COMMIT;

\echo stage copy is safe
