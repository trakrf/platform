package presence

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var t0 = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

func ip(v int) *int { return &v }

var win10 = SignalTuning{Window: 10 * time.Second}

func TestSignal_LevelIsWindowMeanPerLocation(t *testing.T) {
	s := NewSignal()
	s.Add(11, 1, -50, at(0), win10)
	s.Add(11, 1, -60, at(1000), win10)
	s.Add(22, 2, -70, at(1500), win10)

	lv := s.Levels(at(2000))
	require.Len(t, lv, 2)
	assert.Equal(t, -55.0, lv[1].Mean)
	assert.Equal(t, 11, lv[1].ScanPoint)
	assert.Equal(t, at(1000), lv[1].Last)
	assert.Equal(t, 2, lv[1].Reads)
	assert.Equal(t, -70.0, lv[2].Mean)
}

func TestSignal_PruneDropsReadsAtOrBeforeTheCutoff(t *testing.T) {
	s := NewSignal()
	s.Add(11, 1, -50, at(0), win10)
	s.Add(11, 1, -60, at(5000), win10)

	// A read exactly one window old no longer counts (the arbiter's rule).
	s.Prune(at(10_000))
	assert.Equal(t, -60.0, s.Levels(at(10_000))[1].Mean)

	s.Prune(at(15_000))
	assert.True(t, s.Empty())
}

func TestSignal_LevelsDoesNotMutate(t *testing.T) {
	s := NewSignal()
	s.Add(11, 1, -50, at(0), win10)
	assert.Empty(t, s.Levels(at(20_000)), "out of the window")
	assert.False(t, s.Empty(), "Levels leaves pruning to Prune")
}

func TestSignal_StrongestScanPointOfALocationWins_TiesToLowerID(t *testing.T) {
	s := NewSignal()
	s.Add(22, 1, -50, at(0), win10)
	s.Add(11, 1, -50, at(0), win10)
	s.Add(33, 1, -60, at(0), win10)
	assert.Equal(t, 11, s.Levels(at(0))[1].ScanPoint)
}

func TestSignal_OffsetCalibratesAndFloorRejects(t *testing.T) {
	s := NewSignal()
	tune := SignalTuning{Window: 10 * time.Second, OffsetDB: 8, FloorDBm: ip(-80)}
	assert.True(t, s.Add(11, 1, -60, at(0), tune))
	assert.Equal(t, -52.0, s.Levels(at(0))[1].Mean, "raw -60 + 8 dB offset")

	assert.False(t, s.Add(22, 2, -90, at(0), tune), "-82 calibrated is below the -80 floor")
	assert.NotContains(t, s.Levels(at(0)), 2)
}

func TestSignal_UnusableRSSIIsRejected(t *testing.T) {
	s := NewSignal()
	assert.False(t, s.Add(11, 1, 0, at(0), win10), "0 is the parser's no-RSSI value")
	assert.True(t, s.Empty())
}

func TestSignal_MinReadsHidesAThinScanPoint(t *testing.T) {
	s := NewSignal()
	tune := SignalTuning{Window: 10 * time.Second, MinReads: 2}
	s.Add(11, 1, -50, at(0), tune)
	assert.Empty(t, s.Levels(at(0)))
	s.Add(11, 1, -52, at(500), tune)
	assert.Equal(t, -51.0, s.Levels(at(500))[1].Mean)
}

func TestSignal_ScanPointMovedToAnotherLocationStartsOver(t *testing.T) {
	s := NewSignal()
	s.Add(11, 1, -50, at(0), win10)
	s.Add(11, 2, -70, at(100), win10)
	lv := s.Levels(at(100))
	assert.NotContains(t, lv, 1)
	assert.Equal(t, -70.0, lv[2].Mean)
}

func TestSignal_CloneIsIndependent(t *testing.T) {
	s := NewSignal()
	s.Add(11, 1, -50, at(0), win10)
	c := s.Clone()
	c.Add(11, 1, -70, at(100), win10)
	assert.Equal(t, -50.0, s.Levels(at(100))[1].Mean)
	assert.Equal(t, -60.0, c.Levels(at(100))[1].Mean)
}

func TestStrongest(t *testing.T) {
	_, ok := Strongest(nil)
	assert.False(t, ok)

	alone, ok := Strongest(map[int]Level{3: {Mean: -60}})
	require.True(t, ok)
	assert.Equal(t, 3, alone.LocationID)
	assert.True(t, math.IsInf(alone.LeadDB, 1))
	assert.Zero(t, alone.RunnerUp)

	l, _ := Strongest(map[int]Level{1: {Mean: -60}, 2: {Mean: -55}, 3: {Mean: -70}})
	assert.Equal(t, Live{LocationID: 2, LeadDB: 5, RunnerUp: 1}, l)

	tie, _ := Strongest(map[int]Level{5: {Mean: -60}, 4: {Mean: -60}})
	assert.Equal(t, 4, tie.LocationID, "ties go to the lower location id")
	assert.Equal(t, 0.0, tie.LeadDB)
}
