package arbitration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/storage"
)

type orgTier struct {
	o     presence.Overrides
	calls int
}

func (f *orgTier) Org(context.Context, int) presence.Overrides { f.calls++; return f.o }

// The tiers reach the arbiter: the org's offset is overridden by each scan
// point's own, which lifts B's raw -64 to -54 against A's -60, a 6 dB lead.
func TestStageResolvesTheTiersPerScanPoint(t *testing.T) {
	st := NewStage(New(testConfig()), &fakeSeedStore{})
	tier := &orgTier{o: presence.Overrides{OffsetDB: ptr(-20)}}
	st.SetTuning(presence.System(10*time.Second, 6), tier)

	a, b := resolved(spA, locA, -60), resolved(spB, locB, -64)
	a.PresenceTuning = []byte(`{"offset_db": 0}`)
	b.PresenceTuning = []byte(`{"offset_db": 10}`)
	var got map[int]storage.ArbitratedLocation
	for i := 0; i <= 12; i++ {
		run := st.Begin(scandevice.DeviceTypeGLS10)
		var err error
		got, err = run.Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{
			OrgID: org, ReceivedAt: recv.Add(time.Duration(i) * 500 * time.Millisecond), Reads: []storage.ResolvedRead{a, b},
		})
		require.NoError(t, err)
		run.Committed()
	}
	assert.Equal(t, locB, got[asset].LocationID)
	assert.Equal(t, 13, tier.calls, "the org tier is read once per scan")
}

func TestRunLiveAndStoredAreOnlyKnownAfterCommit(t *testing.T) {
	st := NewStage(New(testConfig()), &fakeSeedStore{})
	run := st.Begin(scandevice.DeviceTypeGLS10)
	_, err := run.Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{
		OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spA, locA, -50), resolved(spB, locB, -58)},
	})
	require.NoError(t, err)
	assert.Nil(t, run.Live(), "a scan that never commits reports nothing")
	run.Committed()
	assert.Equal(t, map[int]presence.Live{asset: {LocationID: locA, LeadDB: 8, RunnerUp: locB}}, run.Live())
	assert.Equal(t, map[int]int{asset: locA}, run.Stored())
}

type scanTx struct{ pgx.Tx }

type fakeSeedStore struct {
	prev   map[int]storage.PreviousLocation
	err    error
	calls  int
	before time.Time
	ids    []int
	tx     pgx.Tx
}

func (f *fakeSeedStore) PreviousAssetLocationsTx(_ context.Context, tx pgx.Tx, _ int, ids []int, before time.Time) (map[int]storage.PreviousLocation, error) {
	f.calls++
	f.tx, f.ids, f.before = tx, ids, before
	return f.prev, f.err
}

func resolved(sp, loc, rssi int) storage.ResolvedRead {
	return storage.ResolvedRead{AssetID: asset, ScanPointID: sp, LocationID: ptr(loc), RSSI: rssi}
}

var recv = time.Date(2026, 11, 27, 12, 0, 30, 250, time.UTC)

func TestStageSeedsFromTheStoredLocationIncludingThisMinute(t *testing.T) {
	store := &fakeSeedStore{prev: map[int]storage.PreviousLocation{asset: {LocationID: ptr(locA)}}}
	st := NewStage(New(testConfig()), store)
	tx := scanTx{}

	got, err := st.Begin(scandevice.DeviceTypeGLS10).Arbitrate(context.Background(), tx, storage.ArbitrateInput{
		OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spB, locB, -80)},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, store.calls)
	assert.Equal(t, tx, store.tx, "lookup runs on the scan transaction")
	assert.Equal(t, []int{asset}, store.ids)
	assert.Equal(t, recv.Truncate(time.Minute).Add(time.Minute), store.before, "this minute's row counts")
	assert.Equal(t, storage.ArbitratedLocation{LocationID: locA, Hold: true}, got[asset],
		"seeded location not heard yet: hold")
}

// The stored row's time reaches the arbiter: a row from days ago does not hold
// the asset, a row from moments ago does.
func TestStageSeedsWithTheStoredRowsTime(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration
		want storage.ArbitratedLocation
	}{
		{"days old", 6 * 24 * time.Hour, storage.ArbitratedLocation{LocationID: locB, ScanPointID: spB}},
		{"moments old", 30 * time.Second, storage.ArbitratedLocation{LocationID: locA, Hold: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeSeedStore{prev: map[int]storage.PreviousLocation{asset: {LocationID: ptr(locA), LastSeen: recv.Add(-tc.age)}}}
			got, err := NewStage(New(testConfig()), store).Begin(scandevice.DeviceTypeGLS10).Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{
				OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spB, locB, -80)},
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got[asset])
		})
	}
}

func TestStageAssignsAndAppliesOnlyOnCommit(t *testing.T) {
	store := &fakeSeedStore{}
	st := NewStage(New(testConfig()), store)
	in := storage.ArbitrateInput{OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spA, locA, -50)}}

	run := st.Begin(scandevice.DeviceTypeGLS10)
	got, err := run.Arbitrate(context.Background(), scanTx{}, in)
	require.NoError(t, err)
	assert.Equal(t, storage.ArbitratedLocation{LocationID: locA, ScanPointID: spA}, got[asset])
	// Rolled back: never committed, so the next scan seeds again.
	_, err = st.Begin(scandevice.DeviceTypeGLS10).Arbitrate(context.Background(), scanTx{}, in)
	require.NoError(t, err)
	assert.Equal(t, 2, store.calls)

	run = st.Begin(scandevice.DeviceTypeGLS10)
	_, err = run.Arbitrate(context.Background(), scanTx{}, in)
	require.NoError(t, err)
	run.Committed()
	_, err = st.Begin(scandevice.DeviceTypeGLS10).Arbitrate(context.Background(), scanTx{}, in)
	require.NoError(t, err)
	assert.Equal(t, 3, store.calls, "committed state needs no seed")
}

func TestStageUsesTheServerReceiveTime(t *testing.T) {
	st := NewStage(New(testConfig()), &fakeSeedStore{})
	r := resolved(spA, locA, -50)
	r.ReaderTimestamp = recv.Add(-time.Hour) // a gateway clock is not trusted across gateways
	run := st.Begin(scandevice.DeviceTypeGLS10)
	_, err := run.Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{r}})
	require.NoError(t, err)
	run.Committed()

	// B is far stronger from here, but only 4s of server time pass: no switch.
	run = st.Begin(scandevice.DeviceTypeGLS10)
	got, err := run.Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{OrgID: org, ReceivedAt: recv.Add(time.Second), Reads: []storage.ResolvedRead{resolved(spB, locB, -20)}})
	require.NoError(t, err)
	run.Committed()
	run = st.Begin(scandevice.DeviceTypeGLS10)
	got, err = run.Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{OrgID: org, ReceivedAt: recv.Add(5 * time.Second), Reads: []storage.ResolvedRead{resolved(spB, locB, -20)}})
	require.NoError(t, err)
	assert.Equal(t, locA, got[asset].LocationID)
}

func TestStageLeavesUndecidedAssetsOut(t *testing.T) {
	st := NewStage(New(testConfig()), &fakeSeedStore{})
	got, err := st.Begin(scandevice.DeviceTypeGLS10).Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{
		OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spA, locA, 0)},
	})
	require.NoError(t, err)
	assert.Empty(t, got, "no usable RSSI and nothing stored: stored as observed")
}

func TestStageSeedLookupErrorFailsTheScan(t *testing.T) {
	st := NewStage(New(testConfig()), &fakeSeedStore{err: errors.New("db down")})
	_, err := st.Begin(scandevice.DeviceTypeGLS10).Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{
		OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spA, locA, -50)},
	})
	require.Error(t, err)
}

// Each org's actor has its own stage, so the asset gauge is their sum.
func TestAssetGaugeSumsEveryStage(t *testing.T) {
	m := &dto.Metric{}
	gauge := func() float64 {
		require.NoError(t, metricAssets.Write(m))
		return m.GetGauge().GetValue()
	}
	before := gauge()
	for range 2 {
		run := NewStage(New(testConfig()), &fakeSeedStore{}).Begin(scandevice.DeviceTypeGLS10)
		_, err := run.Arbitrate(context.Background(), scanTx{}, storage.ArbitrateInput{
			OrgID: org, ReceivedAt: recv, Reads: []storage.ResolvedRead{resolved(spA, locA, -50)},
		})
		require.NoError(t, err)
		run.Committed()
	}
	assert.Equal(t, 2.0, gauge()-before)
}
