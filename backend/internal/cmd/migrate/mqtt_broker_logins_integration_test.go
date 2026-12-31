//go:build integration
// +build integration

// The MQTT broker's logins: the tables the app writes and the broker's login
// sync reads through trakrf.mqtt_broker_logins() (ADR 0029).
package migrate

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/trakrf/platform/backend/migrations"
)

// testHash has the shape of a Mosquitto PBKDF2-SHA512 hash at 101 rounds.
var testHash = "$7$101$" + strings.Repeat("A", 16) + "$" + strings.Repeat("A", 86) + "=="

// mqttLoginsDB migrates a new database to the latest version and adds the orgs
// acme and acme-west. The pool is a superuser's.
func mqttLoginsDB(ctx context.Context, t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	latest, err := migrations.Latest()
	if err != nil {
		t.Fatal(err)
	}
	dbURL, pool := provisionFileHistoryDB(ctx, t)
	mustExec(ctx, t, pool, "ALTER DATABASE "+fileHistoryTestDB+" SET app.obfuscation_key = '"+stageCopyObfuscationKey+"'")
	if err := migrateWith(ctx, dbURL, imageUpTo(t, latest)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// A new pool: the obfuscation key reaches only sessions opened after it was set.
	pool = poolAs(ctx, t, dbURL, fileHistoryTestDB, "", "")
	mustExec(ctx, t, pool, `INSERT INTO trakrf.organizations (name, identifier)
		VALUES ('Acme', 'acme'), ('Acme West', 'acme-west')`)
	return dbURL, pool
}

func orgID(ctx context.Context, t *testing.T, pool *pgxpool.Pool, slug string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(ctx, `SELECT id FROM trakrf.organizations WHERE identifier = $1`, slug).Scan(&id); err != nil {
		t.Fatalf("org %s: %v", slug, err)
	}
	return id
}

func addLogin(ctx context.Context, pool *pgxpool.Pool, org int64, username, scope, hash string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx, `INSERT INTO trakrf.mqtt_logins (org_id, username, scope, password_hash)
		VALUES ($1, $2, $3, $4) RETURNING id`, org, username, scope, hash).Scan(&id)
	return id, err
}

func addRule(ctx context.Context, pool *pgxpool.Pool, org, login int64, access, topic string) error {
	_, err := pool.Exec(ctx, `INSERT INTO trakrf.mqtt_login_rules (org_id, login_id, access, topic)
		VALUES ($1, $2, $3, $4)`, org, login, access, topic)
	return err
}

// wantCode fails unless err is a Postgres error with the given SQLSTATE, or nil
// when code is "".
func wantCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Errorf("%s: %v, want it accepted", what, err)
		}
		return
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Errorf("%s: got %v, want SQLSTATE %s", what, err, code)
	}
}

func TestMQTTLogins_Checks(t *testing.T) {
	ctx := context.Background()
	_, pool := mqttLoginsDB(ctx, t)
	acme, west := orgID(ctx, t, pool, "acme"), orgID(ctx, t, pool, "acme-west")

	const check, unique, foreign = "23514", "23505", "23503"
	for _, tc := range []struct {
		username, scope, hash, code string
	}{
		{"acme", "org", testHash, ""},
		{"acme.next", "org", testHash, ""},
		{"Acme", "org", testHash, check},
		{"acme.", "org", testHash, check},
		{"-acme", "org", testHash, check},
		{"acme", "part", testHash, check},
		{"acme.x", "other", testHash, check},
		{"acme.r1", "part", strings.Replace(testHash, "$101$", "$100$", 1), check},
		{"acme.r2", "part", "$7$101$" + strings.Repeat("A", 15) + "$" + strings.Repeat("A", 86) + "==", check},
		{"acme.r3", "part", strings.Replace(testHash, "AAAA==", "AA-A==", 1), check},
		{"acme.r4", "part", strings.TrimSuffix(testHash, "=="), check},
	} {
		_, err := addLogin(ctx, pool, acme, tc.username, tc.scope, tc.hash)
		wantCode(t, "login "+tc.username+"/"+tc.scope, err, tc.code)
	}

	dock, err := addLogin(ctx, pool, acme, "acme.dock1", "part", testHash)
	wantCode(t, "login acme.dock1", err, "")
	_, err = addLogin(ctx, pool, west, "acme.dock1", "part", testHash)
	wantCode(t, "second live acme.dock1", err, unique)
	mustExec(ctx, t, pool, "UPDATE trakrf.mqtt_logins SET deleted_at = now() WHERE username = 'acme.dock1'")
	dock, err = addLogin(ctx, pool, acme, "acme.dock1", "part", testHash)
	wantCode(t, "acme.dock1 after the first was deleted", err, "")

	for _, tc := range []struct {
		access, topic, code string
	}{
		{"read", "acme/dock1/#", ""},
		{"readwrite", "trakrf.id/dev1/#", ""},
		{"read", "", check},
		{"read", " acme/x", check},
		{"read", "acme/#/x", check},
		{"read", "acme/a+b", check},
		{"read", "acme/x\n", check},
		{"all", "acme/y", check},
		{"write", "acme/dock1/#", unique},
	} {
		wantCode(t, "rule "+tc.access+" "+tc.topic, addRule(ctx, pool, acme, dock, tc.access, tc.topic), tc.code)
	}
	wantCode(t, "rule naming another org's login", addRule(ctx, pool, west, dock, "read", "acme-west/x"), foreign)

	for _, table := range []string{"mqtt_logins", "mqtt_login_rules"} {
		var on, forced bool
		if err := pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class
			WHERE oid = ('trakrf.' || $1)::regclass`, table).Scan(&on, &forced); err != nil {
			t.Fatal(err)
		}
		if !on || forced {
			t.Errorf("%s: row security on=%v forced=%v, want on and not forced", table, on, forced)
		}
	}
}

// grantsSQL is the app role's blanket grant, re-run after migrations.
const grantsSQL = "../../../../database/sql/03-grants.sql"

const (
	// Hyphenated like the real roles, so the grants block's quoting is exercised.
	testAppRole      = "mqtt-logins-test-app"
	testReadonlyRole = "mqtt-logins-test-readonly"
	brokerRole       = "trakrf-broker"
	testRolePassword = "mqtt-logins-test"
)

// grantsDB is mqttLoginsDB with the roles and default privileges the infra
// grants Job sets up, in place before the broker login migration runs: the app
// role gets full table access and EXECUTE on new functions, the read-only role
// SELECT on new tables. The pool is a superuser's.
func grantsDB(ctx context.Context, t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	admin := poolAs(ctx, t, ownershipAdminURL(t), "postgres", "", "")
	roles := map[string]string{testAppRole: "", testReadonlyRole: " BYPASSRLS", brokerRole: ""}
	for role, extra := range roles {
		mustExec(ctx, t, admin, fmt.Sprintf(`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%s') THEN
				CREATE ROLE %q LOGIN PASSWORD '%s'%s;
			END IF; END $$`, role, role, testRolePassword, extra))
	}
	// Registered before the database exists, so it runs after the database is dropped.
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), ownershipAdminURL(t))
		if err != nil {
			t.Logf("warning: cleanup connect failed: %v", err)
			return
		}
		defer c.Close(context.Background())
		for role := range roles {
			if _, err := c.Exec(context.Background(), fmt.Sprintf("DROP ROLE IF EXISTS %q", role)); err != nil {
				t.Logf("warning: dropping %s failed: %v", role, err)
			}
		}
	})

	latest, err := migrations.Latest()
	if err != nil {
		t.Fatal(err)
	}
	dbURL, pool := provisionFileHistoryDB(ctx, t)
	mustExec(ctx, t, pool, "ALTER DATABASE "+fileHistoryTestDB+" SET app.obfuscation_key = '"+stageCopyObfuscationKey+"'")
	if err := migrateWith(ctx, dbURL, imageUpTo(t, mqttLoginsVersion-1)); err != nil {
		t.Fatalf("migrate to %d: %v", mqttLoginsVersion-1, err)
	}
	mustExec(ctx, t, pool, fmt.Sprintf(`
		GRANT USAGE ON SCHEMA trakrf TO %[1]q, %[2]q, %[3]q;
		ALTER DEFAULT PRIVILEGES IN SCHEMA trakrf GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %[1]q;
		ALTER DEFAULT PRIVILEGES IN SCHEMA trakrf GRANT EXECUTE ON FUNCTIONS TO %[1]q;
		ALTER DEFAULT PRIVILEGES IN SCHEMA trakrf GRANT SELECT ON TABLES TO %[2]q`,
		testAppRole, testReadonlyRole, brokerRole))
	if err := migrateWith(ctx, dbURL, imageUpTo(t, latest)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pool = poolAs(ctx, t, dbURL, fileHistoryTestDB, "", "")
	mustExec(ctx, t, pool, `INSERT INTO trakrf.organizations (name, identifier)
		VALUES ('Acme', 'acme'), ('Acme West', 'acme-west')`)
	return dbURL, pool
}

type brokerRow struct{ username, hash, access, topic string }

func brokerRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool) []brokerRow {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT username, password_hash, access, topic
		FROM trakrf.mqtt_broker_logins() ORDER BY 1, 4, 3`)
	if err != nil {
		t.Fatalf("mqtt_broker_logins: %v", err)
	}
	defer rows.Close()
	var out []brokerRow
	for rows.Next() {
		var r brokerRow
		if err := rows.Scan(&r.username, &r.hash, &r.access, &r.topic); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func mustLogin(ctx context.Context, t *testing.T, pool *pgxpool.Pool, org int64, username, scope string, rules ...[2]string) int64 {
	t.Helper()
	id, err := addLogin(ctx, pool, org, username, scope, testHash)
	if err != nil {
		t.Fatalf("login %s: %v", username, err)
	}
	for _, r := range rules {
		if err := addRule(ctx, pool, org, id, r[0], r[1]); err != nil {
			t.Fatalf("rule %v on %s: %v", r, username, err)
		}
	}
	return id
}

// The broker reads with no org set, as the sync does.
func TestMQTTBrokerLogins_Rows(t *testing.T) {
	ctx := context.Background()
	dbURL, pool := grantsDB(ctx, t)
	acme := orgID(ctx, t, pool, "acme")

	mustLogin(ctx, t, pool, acme, "acme", "org", [2]string{"readwrite", "acme/#"})
	// The stand-in during a password change: its rule comes from the slug alone.
	mustLogin(ctx, t, pool, acme, "acme.next", "org")
	mustLogin(ctx, t, pool, acme, "acme.dock1", "part",
		[2]string{"read", "acme/dock1/#"}, [2]string{"write", "trakrf.id/dev1/#"},
		[2]string{"read", "acme-west/#"}, [2]string{"read", "trakrf.id/#"})
	mustLogin(ctx, t, pool, acme, "acme.empty", "part", [2]string{"read", "acme-west/x"})
	gone := mustLogin(ctx, t, pool, acme, "acme.gone", "org")
	mustExec(ctx, t, pool, fmt.Sprintf("UPDATE trakrf.mqtt_logins SET deleted_at = now() WHERE id = %d", gone))
	// A username that is not its org's; the writer would refuse it.
	mustLogin(ctx, t, pool, acme, "acme-west", "org")
	mustExec(ctx, t, pool, `INSERT INTO trakrf.organizations (name, identifier)
		VALUES ('Old', 'old'), ('Dotted', 'dot.org')`)
	mustLogin(ctx, t, pool, orgID(ctx, t, pool, "old"), "old", "org")
	mustExec(ctx, t, pool, "UPDATE trakrf.organizations SET deleted_at = now() WHERE identifier = 'old'")
	mustLogin(ctx, t, pool, orgID(ctx, t, pool, "dot.org"), "dot.org", "org")

	broker := poolAs(ctx, t, dbURL, fileHistoryTestDB, brokerRole, testRolePassword)
	got := brokerRows(ctx, t, broker)
	want := []brokerRow{
		{"acme", testHash, "readwrite", "acme/#"},
		{"acme.dock1", testHash, "read", "acme/dock1/#"},
		{"acme.dock1", testHash, "write", "trakrf.id/dev1/#"},
		{"acme.next", testHash, "readwrite", "acme/#"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("mqtt_broker_logins() =\n%v\nwant\n%v", got, want)
	}
}

func TestMQTTBrokerLogins_Grants(t *testing.T) {
	ctx := context.Background()
	dbURL, pool := grantsDB(ctx, t)
	acme := orgID(ctx, t, pool, "acme")
	mustLogin(ctx, t, pool, acme, "acme", "org")

	const denied = "42501"
	app := poolAs(ctx, t, dbURL, fileHistoryTestDB, testAppRole, testRolePassword)
	_, err := app.Exec(ctx, "SELECT * FROM trakrf.mqtt_broker_logins()")
	wantCode(t, "app runs the function after the migration", err, denied)

	// Local, CI and edge databases re-run the blanket grants after migrating.
	if _, err := exec.LookPath("psql"); err != nil {
		t.Fatal("psql not found; install the PostgreSQL client")
	}
	if out, err := exec.Command("psql", "-X", "-q", "-d", dbURL, "-v", "app_role="+testAppRole,
		"-f", grantsSQL).CombinedOutput(); err != nil {
		t.Fatalf("03-grants.sql failed: %v\n%s", err, out)
	}

	_, err = app.Exec(ctx, "SELECT * FROM trakrf.mqtt_broker_logins()")
	wantCode(t, "app runs the function after 03-grants.sql", err, denied)

	// The app reads its own org's logins in full.
	conn, err := app.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT set_config('app.current_org_id', $1, false)", fmt.Sprint(acme)); err != nil {
		t.Fatal(err)
	}
	var hash string
	if err := conn.QueryRow(ctx, "SELECT password_hash FROM trakrf.mqtt_logins").Scan(&hash); err != nil || hash != testHash {
		t.Errorf("app reads password_hash: %q, %v", hash, err)
	}

	readonly := poolAs(ctx, t, dbURL, fileHistoryTestDB, testReadonlyRole, testRolePassword)
	var username string
	if err := readonly.QueryRow(ctx, "SELECT username FROM trakrf.mqtt_logins").Scan(&username); err != nil || username != "acme" {
		t.Errorf("read-only reads username: %q, %v", username, err)
	}
	_, err = readonly.Exec(ctx, "SELECT password_hash FROM trakrf.mqtt_logins")
	wantCode(t, "read-only reads password_hash", err, denied)

	broker := poolAs(ctx, t, dbURL, fileHistoryTestDB, brokerRole, testRolePassword)
	if got := brokerRows(ctx, t, broker); len(got) != 1 {
		t.Errorf("broker got %d rows, want 1", len(got))
	}
	// Asked directly: with no org set, a query would stop at the row policy's
	// missing setting before its privilege check.
	for _, table := range []string{"trakrf.mqtt_logins", "trakrf.mqtt_login_rules"} {
		var can bool
		if err := pool.QueryRow(ctx, "SELECT has_any_column_privilege($1, $2, 'SELECT')", brokerRole, table).Scan(&can); err != nil || can {
			t.Errorf("broker can read %s: %v, %v", table, can, err)
		}
	}

	var public bool
	if err := pool.QueryRow(ctx,
		"SELECT has_function_privilege('public', 'trakrf.mqtt_broker_logins()', 'EXECUTE')").Scan(&public); err != nil || public {
		t.Errorf("PUBLIC can execute: %v, %v", public, err)
	}
}
