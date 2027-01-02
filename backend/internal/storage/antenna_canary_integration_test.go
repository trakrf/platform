//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/models/scanread"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// canaryFixture is one CS463 with antenna 1 mapped to the dock.
type canaryFixture struct {
	db         *testutil.TestDB
	org, dev   int
	dock, yard int
}

func newCanaryFixture(t *testing.T) canaryFixture {
	t.Helper()
	db := testutil.SetupTestDBFull(t)
	org := testutil.CreateTestAccount(t, db.AdminPool)
	f := canaryFixture{db: db, org: org, dev: registerDevice(t, db, org, "cs463-214").ID}
	f.dock, f.yard = canaryLocation(t, db, org, "Dock"), canaryLocation(t, db, org, "Yard")
	f.mapAntenna(t, &f.dock)
	return f
}

func canaryLocation(t *testing.T, db *testutil.TestDB, org int, name string) (id int) {
	t.Helper()
	require.NoError(t, db.AdminPool.QueryRow(context.Background(),
		`INSERT INTO trakrf.locations (org_id, external_key, name) VALUES ($1, $2, $2) RETURNING id`,
		org, name).Scan(&id))
	return id
}

func (f canaryFixture) mapAntenna(t *testing.T, location *int) {
	t.Helper()
	_, err := f.db.AdminPool.Exec(context.Background(),
		`UPDATE trakrf.scan_points SET location_id = $1 WHERE scan_device_id = $2`, location, f.dev)
	require.NoError(t, err)
}

func (f canaryFixture) tag(t *testing.T, location int, tagType, value string) {
	t.Helper()
	_, err := f.db.AdminPool.Exec(context.Background(),
		`INSERT INTO trakrf.tags (org_id, location_id, type, value) VALUES ($1, $2, $3, $4)`,
		f.org, location, tagType, value)
	require.NoError(t, err)
}

func (f canaryFixture) read(t *testing.T, at time.Time, reads ...scanread.Read) storage.PersistResult {
	t.Helper()
	res, err := f.db.Store.PersistReads(context.Background(), f.org, f.dev, 1, at, reads)
	require.NoError(t, err)
	return res
}

func (f canaryFixture) sightings(t *testing.T) []scandevice.CanarySighting {
	t.Helper()
	got, err := f.db.Store.ListAntennaSightings(context.Background(), f.org, f.dev, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, got, 1, "an antenna is listed once, read or not")
	return got[0].Sightings
}

// A location's tag must be recognised however it was typed.
func TestAntennaCanary_MatchesTagHoweverTyped(t *testing.T) {
	const epc = "0000000000000000ABC12345"
	for name, typed := range map[string]string{
		"full value":           epc,
		"no leading zeros":     "ABC12345",
		"some leading zeros":   "00ABC12345",
		"lower case":           "0000000000000000abc12345",
		"separators":           "0000-0000-0000-0000-ABC1-2345",
		"lower, short, spaced": "ab:c1 23-45",
	} {
		t.Run(name, func(t *testing.T) {
			f := newCanaryFixture(t)
			f.tag(t, f.dock, "rfid", typed)
			res := f.read(t, time.Now(), scanread.Read{EPC: epc, AntennaPort: 1, RSSI: -52})
			assert.Equal(t, map[string]int{"canary": 1}, res.Dropped)
			assert.Len(t, f.sightings(t), 1)
		})
	}
}

func TestAntennaCanary_KeepsOneRowPerMinute(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "rfid", testEPC)
	minute := time.Now().Add(-10 * time.Minute).Truncate(time.Minute)

	f.read(t, minute.Add(time.Second),
		scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -50},
		scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -60})
	f.read(t, minute.Add(30*time.Second), scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -55})
	f.read(t, minute.Add(40*time.Second), scanread.Read{EPC: testEPC, AntennaPort: 1}) // no RSSI
	f.read(t, minute.Add(61*time.Second), scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -57})

	type row struct{ Reads, RSSICount, Sum, Min, Max, Last int }
	rows, err := f.db.AdminPool.Query(context.Background(),
		`SELECT read_count, rssi_count, rssi_sum, rssi_min, rssi_max, last_rssi
		 FROM trakrf.antenna_canary_minutes WHERE org_id = $1 ORDER BY bucket`, f.org)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	require.NoError(t, err)
	assert.Equal(t, []row{{4, 3, -165, -60, -50, -55}, {1, 1, -57, -57, -57, -57}}, got)

	s := f.sightings(t)
	require.Len(t, s, 1, "only the latest minute is the sighting")
	assert.WithinDuration(t, minute.Add(61*time.Second), s[0].LastSeenAt, time.Millisecond)
	require.NotNil(t, s[0].RSSI)
	assert.Equal(t, -57, *s[0].RSSI)
}

// A canary must leave no other trace, and must not disturb asset reads beside it.
func TestAntennaCanary_DoesNotTouchAssets(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "rfid", "CA11")
	registerRFIDTag(t, f.db, f.org, testEPC)
	res := f.read(t, time.Now(),
		scanread.Read{EPC: "CA11", AntennaPort: 1, RSSI: -52},
		scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -52},
		scanread.Read{EPC: "DEAD", AntennaPort: 1, RSSI: -52})
	assert.Equal(t, 1, res.Inserted)
	assert.Len(t, res.Resolved, 1)
	assert.Equal(t, map[string]int{"canary": 1, "no_asset": 1}, res.Dropped)
	assert.Equal(t, 1, countAssetScans(t, f.db, f.org))
}

func TestAntennaCanary_StoredOnTheArbitratedPath(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "ble", testEPC)
	_, err := f.db.Store.PersistReadsArbitrated(context.Background(), f.org, f.dev, 1, time.Now(),
		[]scanread.Read{{EPC: testEPC, AntennaPort: 1, RSSI: -52}}, nil, nil)
	require.NoError(t, err)
	assert.Len(t, f.sightings(t), 1)
}

// A barcode label is never read by radio, even when its value is valid hex.
func TestAntennaCanary_BarcodeIsNotACanary(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "barcode", "C12")
	res := f.read(t, time.Now(), scanread.Read{EPC: "C12", AntennaPort: 1})
	assert.Equal(t, map[string]int{"no_asset": 1}, res.Dropped)
}

// A value that is not hex shares its key with an unrelated EPC.
func TestAntennaCanary_NonHexTagNeverMatches(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "rfid", "LOC-12") // normalized_value C12
	res := f.read(t, time.Now(), scanread.Read{EPC: "000000000000000000000C12", AntennaPort: 1})
	assert.Equal(t, map[string]int{"no_asset": 1}, res.Dropped)
}

// Two locations' tags that differ only in leading zeros: the one written most
// like the read wins, whichever was registered first.
func TestAntennaCanary_ClosestTagWins(t *testing.T) {
	const full = "00000000000000000000ABC1"
	for _, epc := range []string{full, "ABC1"} {
		t.Run(epc, func(t *testing.T) {
			f := newCanaryFixture(t)
			f.tag(t, f.yard, "rfid", "ABC1")
			f.tag(t, f.dock, "rfid", full)
			f.read(t, time.Now(), scanread.Read{EPC: epc, AntennaPort: 1, RSSI: -52})
			s := f.sightings(t)
			require.Len(t, s, 1)
			assert.Equal(t, map[string]string{full: "Dock", "ABC1": "Yard"}[epc], s[0].LocationName)
		})
	}
}

// Correcting the mapping must take effect without a new read.
func TestAntennaCanary_JudgedAgainstTheCurrentMapping(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.yard, "rfid", testEPC)
	f.read(t, time.Now(), scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -52})
	judge := func() scandevice.AntennaCanary {
		a, err := f.db.Store.ListAntennaSightings(context.Background(), f.org, f.dev, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		return scandevice.JudgeCanaries(a, nil, time.Now()).Antennas[0]
	}
	got := judge()
	assert.Equal(t, scandevice.CanaryNone, got.State)
	require.Len(t, got.Mismatches, 1)
	assert.Equal(t, "Yard", got.Mismatches[0].LocationName)

	f.mapAntenna(t, &f.yard)
	got = judge()
	assert.Equal(t, scandevice.CanaryLive, got.State)
	assert.Empty(t, got.Mismatches)
}

// A canary retired on purpose must not leave its antenna red.
func TestAntennaCanary_RemovedTagIsForgotten(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "rfid", testEPC)
	f.read(t, time.Now(), scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -52})
	require.Len(t, f.sightings(t), 1)
	_, err := f.db.AdminPool.Exec(context.Background(),
		`UPDATE trakrf.tags SET deleted_at = now() WHERE org_id = $1`, f.org)
	require.NoError(t, err)
	assert.Empty(t, f.sightings(t))
}

func TestAntennaCanary_IsolatedByOrg(t *testing.T) {
	f := newCanaryFixture(t)
	f.tag(t, f.dock, "rfid", testEPC)
	f.read(t, time.Now(), scanread.Read{EPC: testEPC, AntennaPort: 1, RSSI: -52})
	got, err := f.db.Store.ListAntennaSightings(context.Background(), f.org+1, f.dev, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, got)
}
