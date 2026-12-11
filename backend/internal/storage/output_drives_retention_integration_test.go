//go:build integration

package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// output_drives is a hypertable with 7-day chunks and a 30-day retention
// policy, and is never compressed: Timescale does not enforce RLS on
// compressed chunks.
func TestOutputDrives_IsA30DayHypertableWithoutCompression(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()

	var chunk, dropAfter string
	var compressed bool
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		SELECT d.time_interval::text, h.compression_enabled
		  FROM timescaledb_information.dimensions d
		  JOIN timescaledb_information.hypertables h USING (hypertable_schema, hypertable_name)
		 WHERE d.hypertable_name = 'output_drives' AND d.column_name = 'driven_at'`).Scan(&chunk, &compressed))
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		SELECT config->>'drop_after' FROM timescaledb_information.jobs
		 WHERE hypertable_name = 'output_drives' AND proc_name = 'policy_retention'`).Scan(&dropAfter))

	assert.Equal(t, "7 days", chunk)
	assert.Equal(t, "30 days", dropAfter)
	assert.False(t, compressed)
}

// Deleting an alarm keeps its drive rows: only alarm_event_id goes NULL, never
// org_id, so an alarm_events retention can never be blocked by drive rows.
func TestOutputDrives_AlarmDeleteNullsOnlyTheAlarmID(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	horn := createOutput(t, db, orgID, "horn")
	dev := registerDevice(t, db, orgID, "cs463-214")
	asset := testutil.CreateTestAsset(t, db.AdminPool, orgID, "alarm-asset")
	alarmID, err := db.Store.InsertAlarmEvent(ctx, orgID, storage.AlarmEventRow{
		AssetID: asset.ID, ScanPointID: scanPointID(t, db, orgID, dev.ID), EPC: testEPC, RSSI: -50, FiredAt: time.Now(),
	})
	require.NoError(t, err)
	require.NoError(t, db.Store.RecordOutputDrives(ctx, orgID, storage.OutputDriveRow{
		OutputDeviceID: horn, AlarmEventID: &alarmID, On: true, Cause: storage.DriveCauseAlarmRetry, DrivenAt: time.Now(),
	}))

	_, err = db.AdminPool.Exec(ctx, `DELETE FROM trakrf.alarm_events WHERE id = $1`, alarmID)
	require.NoError(t, err)

	got, err := db.Store.ListOutputDrives(ctx, orgID, horn, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Nil(t, got[0].AlarmEventID)
	assert.Equal(t, "alarm_retry", got[0].Cause)
}

// A drive row cannot name another org's output device, even written past RLS.
func TestOutputDrives_CrossOrgDeviceIsRejected(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgA := testutil.CreateTestAccount(t, db.AdminPool)
	var orgB int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.organizations (name, identifier, is_active)
		 VALUES ('Test Organization B', 'test-org-b', true) RETURNING id`).Scan(&orgB))
	horn := createOutput(t, db, orgA, "horn")

	_, err := db.AdminPool.Exec(ctx, `
		INSERT INTO trakrf.output_drives (org_id, output_device_id, edge, cause, result, latency_ms, driven_at)
		VALUES ($1, $2, 'on', 'test', 'ok', 1, now())`, orgB, horn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "output_drives_output_device_fkey")
}

// One call writes every drive of a fire.
func TestRecordOutputDrives_WritesEveryRow(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	horn := createOutput(t, db, orgID, "horn")
	t0 := time.Now()

	require.NoError(t, db.Store.RecordOutputDrives(ctx, orgID,
		storage.OutputDriveRow{OutputDeviceID: horn, On: true, Cause: storage.DriveCauseTest, DrivenAt: t0},
		storage.OutputDriveRow{OutputDeviceID: horn, On: false, Cause: storage.DriveCauseTest, DrivenAt: t0.Add(time.Second)},
	))
	require.NoError(t, db.Store.RecordOutputDrives(ctx, orgID)) // nothing to write

	got, err := db.Store.ListOutputDrives(ctx, orgID, horn, 10)
	require.NoError(t, err)
	assert.Len(t, got, 2)
}

// A row the database rejects costs only itself: the fire's other rows land,
// and the error is still returned for the caller to log. Error text with NUL
// and invalid UTF-8 is cleaned, not rejected.
func TestRecordOutputDrives_ABadRowCostsOnlyItself(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	horn := createOutput(t, db, orgID, "horn")
	t0 := time.Now()

	err := db.Store.RecordOutputDrives(ctx, orgID,
		storage.OutputDriveRow{OutputDeviceID: horn, On: true, Cause: storage.DriveCauseTest, DrivenAt: t0},
		storage.OutputDriveRow{OutputDeviceID: -1, On: true, Cause: storage.DriveCauseTest, DrivenAt: t0},
		storage.OutputDriveRow{OutputDeviceID: horn, On: true, Cause: storage.DriveCauseTest, DrivenAt: t0.Add(time.Second),
			Err: errors.New("bad\x00 body \xff")},
	)
	require.Error(t, err, "the rejected row is still reported")

	got, err := db.Store.ListOutputDrives(ctx, orgID, horn, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.NotNil(t, got[0].Error)
	assert.Equal(t, "bad body �", *got[0].Error)
}
