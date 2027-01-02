//go:build integration
// +build integration

// Migration 000076 recomputes the stored tags.normalized_value of existing rows.
package migrate

import (
	"context"
	"testing"
)

func TestNormalizeTagValue_ExistingRowsRecomputed(t *testing.T) {
	ctx := context.Background()
	dbURL, pool := provisionFileHistoryDB(ctx, t)
	mustExec(ctx, t, pool, "ALTER DATABASE "+fileHistoryTestDB+" SET app.obfuscation_key = '"+stageCopyObfuscationKey+"'")
	if err := migrateWith(ctx, dbURL, imageUpTo(t, 75)); err != nil {
		t.Fatalf("migrate to 75: %v", err)
	}

	// A new pool: the obfuscation key reaches only sessions opened after it was set.
	pool = poolAs(ctx, t, dbURL, fileHistoryTestDB, "", "")
	mustExec(ctx, t, pool, `INSERT INTO trakrf.organizations (name, identifier) VALUES ('Acme', 'acme')`)
	mustExec(ctx, t, pool, `INSERT INTO trakrf.assets (org_id, external_key, name)
		SELECT id, 'a', 'a' FROM trakrf.organizations`)

	// Stored value -> key before, key after.
	want := map[string][2]string{
		"0000ABC1":  {"0ABC1", "ABC1"},
		"fed2":      {"FED2", "FED2"},
		"00:0c:4d":  {"0C4D", "C4D"},
		"000010023": {"10023", "10023"},
		"0000":      {"0", "0"},
		"XYZ":       {"", ""},
	}
	for value := range want {
		if _, err := pool.Exec(ctx, `INSERT INTO trakrf.tags (org_id, asset_id, type, value)
			SELECT org_id, id, 'rfid', $1 FROM trakrf.assets`, value); err != nil {
			t.Fatalf("insert tag %q: %v", value, err)
		}
	}

	check := func(stage string, i int) {
		t.Helper()
		for value, keys := range want {
			var stored, direct string
			if err := pool.QueryRow(ctx, `SELECT normalized_value, trakrf.normalize_tag_value(value)
				FROM trakrf.tags WHERE value = $1`, value).Scan(&stored, &direct); err != nil {
				t.Fatalf("%s: read tag %q: %v", stage, value, err)
			}
			if stored != keys[i] || direct != keys[i] {
				t.Errorf("%s: %q stored %q, function %q, want %q", stage, value, stored, direct, keys[i])
			}
		}
	}
	check("before", 0)

	if err := migrateWith(ctx, dbURL, imageUpTo(t, 76)); err != nil {
		t.Fatalf("migrate to 76: %v", err)
	}
	check("after", 1)

	var indexValid, touched bool
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT indisvalid FROM pg_index WHERE indexrelid = 'trakrf.idx_tags_normalized_value'::regclass),
		EXISTS (SELECT 1 FROM trakrf.tags WHERE updated_at <> created_at)`).Scan(&indexValid, &touched); err != nil {
		t.Fatal(err)
	}
	if !indexValid {
		t.Error("idx_tags_normalized_value is not valid after the rewrite")
	}
	if touched {
		t.Error("the migration changed updated_at on existing tags")
	}
}
