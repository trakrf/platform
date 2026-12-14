//go:build integration
// +build integration

package migrate

import (
	"context"
	"testing"
	"testing/fstest"
)

// A migration that gives up on a lock leaves no trace: the ledger is clean at
// the previous version, and the next run applies the file. Any other failure
// still leaves the ledger dirty.
func TestRun_ALockTimeoutLeavesTheLedgerClean(t *testing.T) {
	ctx := context.Background()
	dbURL, pool := provisionFileHistoryDB(ctx, t)

	image := fstest.MapFS{
		"000001_base.up.sql":  table("base"),
		"000003_items.up.sql": table("items"),
	}
	if err := migrateWith(ctx, dbURL, image); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	image["000004_tags.up.sql"] = table("tags")
	image["000006_busy.up.sql"] = &fstest.MapFile{Data: []byte(`
		SET LOCAL lock_timeout = '200ms';
		CREATE TABLE trakrf.half (id int);
		ALTER TABLE trakrf.base ADD COLUMN extra int;`)}

	busy, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Rollback(ctx) //nolint:errcheck // released below
	if _, err := busy.Exec(ctx, "SELECT * FROM trakrf.base"); err != nil {
		t.Fatal(err)
	}

	if err := migrateWith(ctx, dbURL, image); err == nil {
		t.Fatal("want the lock timeout reported")
	}
	s := readState(ctx, t, pool)
	if s.version != 4 || s.dirty || len(s.files) != 3 {
		t.Fatalf("ledger = %+v, want clean at 4 with 3 files recorded", s)
	}
	if tableExists(ctx, t, pool, "half") {
		t.Error("the failed file left a table behind")
	}

	if err := busy.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := migrateWith(ctx, dbURL, image); err != nil {
		t.Fatalf("retry once the lock is free: %v", err)
	}
	if s := readState(ctx, t, pool); s.version != 6 || s.dirty {
		t.Fatalf("ledger = %+v, want clean at 6", s)
	}

	image["000007_broken.up.sql"] = &fstest.MapFile{Data: []byte("SELECT 1/0;")}
	if err := migrateWith(ctx, dbURL, image); err == nil {
		t.Fatal("want the broken file reported")
	}
	if s := readState(ctx, t, pool); s.version != 7 || !s.dirty {
		t.Errorf("ledger = %+v, want dirty at 7", s)
	}
}
