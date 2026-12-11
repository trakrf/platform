//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/testutil"
)

// The location-delete guard reads latest-scan-per-asset from the
// asset_scan_latest CAGG below a cut, and from the raw scans at or above it. The
// cut sits a few minutes under the CAGG's watermark. These tests pin each
// source and the cases a fixed-window tail gets wrong.

// caggWatermark is the instant below which asset_scan_latest is materialized.
func caggWatermark(t *testing.T, pool *pgxpool.Pool) time.Time {
	t.Helper()
	var wm time.Time
	err := pool.QueryRow(context.Background(), `
		SELECT _timescaledb_functions.to_timestamp(_timescaledb_functions.cagg_watermark(h.id))
		FROM timescaledb_information.continuous_aggregates c
		JOIN _timescaledb_catalog.hypertable h
		  ON h.schema_name = c.materialization_hypertable_schema
		 AND h.table_name = c.materialization_hypertable_name
		WHERE c.view_schema = 'trakrf' AND c.view_name = 'asset_scan_latest'
	`).Scan(&wm)
	require.NoError(t, err)
	return wm
}

func countAt(t *testing.T, db *testutil.TestDB, orgID, locationID int) int {
	t.Helper()
	n, err := db.Store.CountActiveAssetsAtLocation(context.Background(), orgID, locationID)
	require.NoError(t, err)
	return n
}

func TestCountActiveAssetsAtLocation_MaterializedScanCounts(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	asset := testutil.CreateTestAsset(t, db.AdminPool, orgID, "GUARD-MAT")
	loc := seedLocation(t, db.AdminPool, orgID, "GUARD-MAT-A", "Bay A")
	empty := seedLocation(t, db.AdminPool, orgID, "GUARD-MAT-B", "Bay B")

	seedScan(t, db.AdminPool, orgID, asset.ID, &loc, time.Now().Add(-2*time.Hour))
	testutil.RefreshAssetScanLatest(t, db.AdminPool)

	require.Equal(t, 1, countAt(t, db, orgID, loc))
	require.Equal(t, 0, countAt(t, db, orgID, empty), "a location never scanned holds no assets")
}

// A scan newer than the watermark is not in the CAGG yet. It must still move
// the asset: off the location the CAGG has it at, and onto the new one.
func TestCountActiveAssetsAtLocation_UnmaterializedScanMovesTheAsset(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	asset := testutil.CreateTestAsset(t, db.AdminPool, orgID, "GUARD-TAIL")
	from := seedLocation(t, db.AdminPool, orgID, "GUARD-TAIL-A", "From")
	to := seedLocation(t, db.AdminPool, orgID, "GUARD-TAIL-B", "To")

	seedScan(t, db.AdminPool, orgID, asset.ID, &from, time.Now().Add(-2*time.Hour))
	testutil.RefreshAssetScanLatest(t, db.AdminPool)
	// Deliberately not refreshed: the tail alone has to see this one.
	seedScan(t, db.AdminPool, orgID, asset.ID, &to, time.Now().Add(time.Minute))

	require.Equal(t, 0, countAt(t, db, orgID, from))
	require.Equal(t, 1, countAt(t, db, orgID, to))
}

// The refresh has stalled: the watermark is weeks old and a scan sits far above
// it. A tail bounded to the last few minutes would miss that scan and let the
// location be deleted. The guard's tail runs from the watermark, however old.
func TestCountActiveAssetsAtLocation_StalledRefreshStillSeesTheGap(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	asset := testutil.CreateTestAsset(t, db.AdminPool, orgID, "GUARD-GAP")
	old := seedLocation(t, db.AdminPool, orgID, "GUARD-GAP-A", "Old")
	current := seedLocation(t, db.AdminPool, orgID, "GUARD-GAP-B", "Current")

	seedScan(t, db.AdminPool, orgID, asset.ID, &old, time.Now().Add(-60*24*time.Hour))
	testutil.RefreshAssetScanLatest(t, db.AdminPool)

	wm := caggWatermark(t, db.AdminPool)
	gap := time.Now().Add(-20 * 24 * time.Hour)
	require.True(t, wm.Before(gap),
		"setup: the watermark (%s) must be older than the gap scan (%s), or this test is not exercising the stalled case", wm, gap)
	seedScan(t, db.AdminPool, orgID, asset.ID, &current, gap)

	require.Equal(t, 1, countAt(t, db, orgID, current), "a scan in the gap is the asset's latest")
	require.Equal(t, 0, countAt(t, db, orgID, old))
}

// A scan row is the asset's row for its whole minute. A refresh that covers the
// open minute puts the watermark above rows that are still being written, so a
// row written just after it sits below the watermark and outside the CAGG.
func TestCountActiveAssetsAtLocation_ScanIntoAnAlreadyMaterializedMinuteCounts(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	first := testutil.CreateTestAsset(t, db.AdminPool, orgID, "GUARD-MIN-1")
	second := testutil.CreateTestAsset(t, db.AdminPool, orgID, "GUARD-MIN-2")
	loc := seedLocation(t, db.AdminPool, orgID, "GUARD-MIN-A", "Dock")

	minute := time.Now().Truncate(time.Minute)
	seedScan(t, db.AdminPool, orgID, first.ID, &loc, minute)
	testutil.RefreshAssetScanLatest(t, db.AdminPool)
	require.True(t, caggWatermark(t, db.AdminPool).After(minute),
		"setup: the refresh must have materialized the open minute")
	seedScan(t, db.AdminPool, orgID, second.ID, &loc, minute)

	require.Equal(t, 2, countAt(t, db, orgID, loc))
}

// The same minute row moves to another location after it was materialized. The
// CAGG still holds the old location at the same timestamp, and must not win.
func TestCountActiveAssetsAtLocation_MinuteRowMovedAfterMaterializing(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	asset := testutil.CreateTestAsset(t, db.AdminPool, orgID, "GUARD-MOVE")
	from := seedLocation(t, db.AdminPool, orgID, "GUARD-MOVE-A", "From")
	to := seedLocation(t, db.AdminPool, orgID, "GUARD-MOVE-B", "To")

	minute := time.Now().Truncate(time.Minute)
	seedScan(t, db.AdminPool, orgID, asset.ID, &from, minute)
	testutil.RefreshAssetScanLatest(t, db.AdminPool)
	_, err := db.AdminPool.Exec(context.Background(),
		`UPDATE trakrf.asset_scans SET location_id = $1 WHERE timestamp = $2 AND org_id = $3 AND asset_id = $4`,
		to, minute, orgID, asset.ID)
	require.NoError(t, err)

	require.Equal(t, 0, countAt(t, db, orgID, from))
	require.Equal(t, 1, countAt(t, db, orgID, to))
}
