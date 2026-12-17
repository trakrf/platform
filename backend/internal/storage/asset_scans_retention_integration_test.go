//go:build integration

package storage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/testutil"
)

// Asset location history is kept indefinitely: asset_scans has no Timescale
// job of any kind, so nothing drops its chunks. It cannot be compressed either
// (Timescale refuses columnstore on a table with row security), so its growth
// is bounded only by minute granularity.
func TestAssetScans_HistoryIsKeptIndefinitely(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()

	var jobs []string
	rows, err := db.AdminPool.Query(ctx, `
		SELECT proc_name FROM timescaledb_information.jobs
		 WHERE hypertable_schema = 'trakrf' AND hypertable_name = 'asset_scans'`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		jobs = append(jobs, name)
	}
	require.NoError(t, rows.Err())
	assert.Empty(t, jobs, "no retention (or any other) job may drop asset_scans chunks")

	var compressed bool
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		SELECT compression_enabled FROM timescaledb_information.hypertables
		 WHERE hypertable_schema = 'trakrf' AND hypertable_name = 'asset_scans'`).Scan(&compressed))
	assert.False(t, compressed)
}
