package arbitration

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/presence"
)

// The live room is the strongest location before margin and dwell: here B leads
// by 4 dB, short of the 6 dB margin, so the stored room stays A.
func TestEvaluate_LiveRoomIsTheStrongestBeforeTheRules(t *testing.T) {
	a := New(testConfig())
	step(t, a, rd(spA, locA, -60, 0))

	res := a.Evaluate(org, []Read{rd(spB, locB, -56, 500)}, nil)
	got := res.Assignments[asset]
	assert.Equal(t, locA, got.LocationID, "stored room unchanged")
	require.NotNil(t, got.Live)
	assert.Equal(t, presence.Live{LocationID: locB, LeadDB: 4, RunnerUp: locA}, *got.Live)
}

func TestEvaluate_LiveRoomAloneLeadsByInfinity(t *testing.T) {
	a := New(testConfig())
	got := step(t, a, rd(spA, locA, -60, 0))
	require.NotNil(t, got.Live)
	assert.Equal(t, locA, got.Live.LocationID)
	assert.True(t, math.IsInf(got.Live.LeadDB, 1))
}

// A seeded asset whose message has no usable read has a stored room but no live
// one.
func TestEvaluate_NoUsableReadHasNoLiveRoom(t *testing.T) {
	a := New(testConfig())
	res := a.Evaluate(org, []Read{rd(spA, locA, 0, 0)}, map[int]Seed{asset: {LocationID: locA}})
	got, ok := res.Assignments[asset]
	require.True(t, ok)
	assert.Nil(t, got.Live)
}

// Per-scan-point calibration reaches the arbiter: a +10 dB offset on B turns a
// raw 4 dB deficit into a 6 dB lead, which moves the stored room after dwell.
func TestEvaluate_ScanPointOffsetIsApplied(t *testing.T) {
	a := New(testConfig())
	step(t, a, rd(spA, locA, -60, 0))
	boost := presence.SignalTuning{Window: 10 * time.Second, OffsetDB: 10}
	var last Assignment
	for ms := 500; ms <= 7000; ms += 500 {
		b := rd(spB, locB, -64, ms)
		b.Tune = boost
		last = step(t, a, rd(spA, locA, -60, ms), b)
	}
	assert.Equal(t, locB, last.LocationID)
}
