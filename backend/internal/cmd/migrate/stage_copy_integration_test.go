//go:build integration
// +build integration

// database/stage-copy/make_safe.sql is run by an operator with psql, so these
// tests run it with psql too: its exit code is what keeps the backend stopped.
package migrate

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/trakrf/platform/backend/internal/notification/phone"
	"github.com/trakrf/platform/backend/migrations"
)

const (
	makeSafeSQL = "../../../database/stage-copy/make_safe.sql"

	// prodSchemaVersion is what prod runs (v1.6.0). Raise it after a release.
	prodSchemaVersion = 54

	// mqttLoginsVersion is the migration that adds the broker login tables.
	mqttLoginsVersion = 75
)

// provisionStageCopy migrates a new database up to maxVersion and fills every
// table the script cleans.
func provisionStageCopy(ctx context.Context, t *testing.T, maxVersion uint) (string, *pgxpool.Pool) {
	t.Helper()
	dbURL, pool := provisionFileHistoryDB(ctx, t)
	mustExec(ctx, t, pool, "ALTER DATABASE "+fileHistoryTestDB+" SET app.obfuscation_key = '"+stageCopyObfuscationKey+"'")
	if err := migrateWith(ctx, dbURL, imageUpTo(t, maxVersion)); err != nil {
		t.Fatalf("migrate to %d: %v", maxVersion, err)
	}

	// A new pool: the obfuscation key reaches only sessions opened after it was set.
	pool = poolAs(ctx, t, dbURL, fileHistoryTestDB, "", "")
	mustExec(ctx, t, pool, `
		WITH o AS (INSERT INTO trakrf.organizations (name, identifier) VALUES ('Acme', 'acme') RETURNING id),
		u AS (INSERT INTO trakrf.users (email, name, phone, password_hash) VALUES ('a@example.com', 'A', '(555) 123-4567', 'keep-me') RETURNING id),
		k AS (INSERT INTO trakrf.api_keys (org_id, name, scopes, created_by, secret_hash)
			SELECT o.id, 'key', '{assets:read}', u.id, 'h' FROM o, u RETURNING id),
		r1 AS (INSERT INTO trakrf.refresh_tokens (token_type, user_id, token_hash, expires_at)
			SELECT 'session', u.id, 'session', now() + interval '1 day' FROM u),
		r2 AS (INSERT INTO trakrf.refresh_tokens (token_type, api_key_id, token_hash, expires_at)
			SELECT 'api', k.id, 'api', now() + interval '1 day' FROM k),
		i AS (INSERT INTO trakrf.org_invitations (org_id, email, token, expires_at)
			SELECT o.id, 'b@example.com', 't', now() + interval '1 day' FROM o),
		p AS (INSERT INTO trakrf.password_reset_tokens (user_id, token, expires_at)
			SELECT u.id, 't', now() + interval '1 day' FROM u),
		w AS (INSERT INTO trakrf.webhooks (org_id, url, secret) SELECT o.id, 'https://example.com', 's' FROM o),
		j AS (INSERT INTO trakrf.river_job (kind, args, max_attempts) VALUES ('notify', '{}', 3))
		INSERT INTO trakrf.output_devices (org_id, name, transport, base_url)
			SELECT o.id, v.name, v.transport::trakrf.output_transport, v.url
			FROM o, (VALUES ('plug', 'http', 'http://192.0.2.1'), ('horn', 'mqtt', '')) v(name, transport, url)`)
	// Separate statements: the subscription trigger must see the asset and recipient.
	mustExec(ctx, t, pool, `INSERT INTO trakrf.assets (org_id, name, external_key)
		SELECT id, 'Forklift', 'forklift' FROM trakrf.organizations`)
	mustExec(ctx, t, pool, `INSERT INTO trakrf.notification_recipients (org_id, name, email, phone)
		SELECT id, 'Owner', 'owner@example.com', '+15551234567' FROM trakrf.organizations`)
	mustExec(ctx, t, pool, `INSERT INTO trakrf.asset_notification_recipients (org_id, asset_id, recipient_id)
		SELECT a.org_id, a.id, r.id FROM trakrf.assets a JOIN trakrf.notification_recipients r USING (org_id)`)
	// Rows whose rewritten value could collide or not fit: the .invalid address is
	// taken by a deleted user, one email has no room for it, and two recipients
	// have the same number in different formats.
	mustExec(ctx, t, pool, `INSERT INTO trakrf.users (email, name, deleted_at) VALUES
		('taken@example.com', 'Taken', NULL),
		('taken@example.com.invalid', 'Deleted', now()),
		(repeat('x', 243) || '@example.com', 'Long', NULL)`)
	mustExec(ctx, t, pool, `INSERT INTO trakrf.notification_recipients (org_id, name, phone)
		SELECT o.id, v.name, v.phone FROM trakrf.organizations o,
			(VALUES ('Same 1', '(555) 123-4567'), ('Same 2', '555-123-4567')) v(name, phone)`)
	if maxVersion >= mqttLoginsVersion {
		mustExec(ctx, t, pool, `
			WITH l AS (INSERT INTO trakrf.mqtt_logins (org_id, username, scope, password_hash)
				SELECT id, v.username, v.scope, '`+testHash+`'
				FROM trakrf.organizations, (VALUES ('acme', 'org'), ('acme.dock1', 'part')) v(username, scope)
				RETURNING id, org_id, username)
			INSERT INTO trakrf.mqtt_login_rules (org_id, login_id, access, topic)
				SELECT org_id, id, 'read', 'acme/dock1/#' FROM l WHERE username = 'acme.dock1'`)
	}
	return dbURL, pool
}

const stageCopyObfuscationKey = "6f626675736361746f72746573746b657920303132333435363738396162636465"

// imageUpTo returns the embedded migrations up to and including maxVersion.
func imageUpTo(t *testing.T, maxVersion uint) fstest.MapFS {
	t.Helper()
	files, err := migrations.UpFiles(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	image := fstest.MapFS{}
	for _, f := range files {
		if f.Version > maxVersion {
			continue
		}
		body, err := migrations.FS.ReadFile(f.Filename)
		if err != nil {
			t.Fatal(err)
		}
		image[f.Filename] = &fstest.MapFile{Data: body}
	}
	return image
}

func mustExec(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql); err != nil {
		t.Fatalf("exec failed: %v\n%s", err, sql)
	}
}

func runMakeSafe(t *testing.T, dbURL string, args ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("psql"); err != nil {
		t.Fatal("psql not found; install the PostgreSQL client")
	}
	out, err := exec.Command("psql", append([]string{"-X", "-d", dbURL, "-f", makeSafeSQL}, args...)...).CombinedOutput()
	return string(out), err
}

// optionalTables are cleaned when present; prod's older schema lacks them.
var optionalTables = map[string]bool{"mqtt_logins": true, "mqtt_login_rules": true}

// usable counts, per table, the rows that could still act on the outside world.
func usable(ctx context.Context, t *testing.T, pool *pgxpool.Pool) map[string]int {
	t.Helper()
	got := map[string]int{}
	for table, where := range map[string]string{
		"api_keys": "true", "refresh_tokens": "true", "org_invitations": "true",
		"password_reset_tokens": "true", "webhooks": "true", "river_job": "true",
		// The test-fire endpoint ignores is_active, so an address is usable by itself.
		"output_devices":                "is_active OR base_url <> ''",
		"asset_notification_recipients": "is_active",
		"notification_recipients":       "is_active OR email NOT LIKE '%.invalid' OR phone NOT LIKE '+999%'",
		"users":                         "email NOT LIKE '%.invalid' OR phone NOT LIKE '+999%'",
		"mqtt_logins":                   "true", "mqtt_login_rules": "true",
	} {
		if optionalTables[table] {
			var exists bool
			if err := pool.QueryRow(ctx, "SELECT to_regclass('trakrf."+table+"') IS NOT NULL").Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if !exists {
				continue
			}
		}
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM trakrf."+table+" WHERE "+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		got[table] = n
	}
	return got
}

func assertUntouched(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for table, n := range usable(ctx, t, pool) {
		if n == 0 {
			t.Errorf("%s was changed by a run that failed", table)
		}
	}
}

func assertRefused(t *testing.T, out string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("script exited 0, want a failure\n%s", out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("output does not contain %q:\n%s", want, out)
	}
}

// The latest-schema case is also the guard on new tables: it fails when a
// migration adds one that make_safe.sql lists as neither safe nor cleaned.
func TestStageCopy_NothingUsableIsLeft(t *testing.T) {
	latest, err := migrations.Latest()
	if err != nil {
		t.Fatal(err)
	}
	for name, version := range map[string]uint{"prod schema": prodSchemaVersion, "latest schema": latest} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dbURL, pool := provisionStageCopy(ctx, t, version)
			assertUntouched(ctx, t, pool) // the fixture filled every table

			for range 2 { // the second run must change nothing more
				if out, err := runMakeSafe(t, dbURL, "-v", "target=local"); err != nil {
					t.Fatalf("script failed: %v\n%s", err, out)
				}
			}
			for table, n := range usable(ctx, t, pool) {
				if n != 0 {
					t.Errorf("%s: %d usable rows left", table, n)
				}
			}

			var hash, userPhone, email, sms string
			var devices int
			var idsMatch bool
			if err := pool.QueryRow(ctx, `SELECT u.password_hash, u.phone, r.email, r.phone,
				(SELECT count(*) FROM trakrf.output_devices),
				u.phone = '+999' || u.id AND r.email = r.id || '@redacted.invalid' AND r.phone = '+999' || r.id
				FROM trakrf.users u, trakrf.notification_recipients r
				WHERE u.email = 'a@example.com.invalid' AND r.name = 'Owner'`).Scan(
				&hash, &userPhone, &email, &sms, &devices, &idsMatch); err != nil {
				t.Fatal(err)
			}
			if hash != "keep-me" || devices != 2 {
				t.Errorf("password hash %q and %d devices, want both kept", hash, devices)
			}
			if !idsMatch {
				t.Errorf("got user phone %q, recipient %q %q, want them built from the ids", userPhone, email, sms)
			}
			var fallbacks int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM trakrf.users
				WHERE name IN ('Taken', 'Long') AND email = id || '@redacted.invalid'`).Scan(&fallbacks); err != nil {
				t.Fatal(err)
			}
			if fallbacks != 2 {
				t.Errorf("%d users got an address built from their id, want 2", fallbacks)
			}
			// What alert routing does with a number before it sends an SMS.
			for _, number := range []string{userPhone, sms} {
				if got, err := phone.NormalizeE164(number, "US"); err == nil {
					t.Errorf("%s is still sendable, as %s", number, got)
				}
			}
		})
	}
}

func TestStageCopy_FailureChangesNothing(t *testing.T) {
	ctx := context.Background()
	latest, err := migrations.Latest()
	if err != nil {
		t.Fatal(err)
	}
	dbURL, pool := provisionStageCopy(ctx, t, latest)

	// The test server has no cluster_name, so naming stage is naming the wrong server.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"prod target", []string{"-v", "target=trakrf-db-prod"}, "not a stage database"},
		{"stage target on another server", []string{"-v", "target=trakrf-db-stage"}, "this server is"},
		{"no target", nil, "not a stage database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runMakeSafe(t, dbURL, tc.args...)
			assertRefused(t, out, err, tc.want)
			assertUntouched(ctx, t, pool)
		})
	}

	t.Run("unknown table", func(t *testing.T) {
		mustExec(ctx, t, pool, "CREATE TABLE public.device_logins (id int)")
		out, err := runMakeSafe(t, dbURL, "-v", "target=local")
		assertRefused(t, out, err, "public.device_logins")
		assertUntouched(ctx, t, pool)
		mustExec(ctx, t, pool, "DROP TABLE public.device_logins")
	})

	t.Run("partway", func(t *testing.T) {
		// Devices are turned off last, after the tables have been emptied.
		mustExec(ctx, t, pool, `
			CREATE FUNCTION public.boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$;
			CREATE TRIGGER boom BEFORE UPDATE ON trakrf.output_devices FOR EACH ROW EXECUTE FUNCTION public.boom()`)
		out, err := runMakeSafe(t, dbURL, "-v", "target=local")
		assertRefused(t, out, err, "boom")
		assertUntouched(ctx, t, pool)
	})
}
