package scandevice

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestJudgeCanaries(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	dock, yard := 1, 2
	seen := func(loc int, ago time.Duration) CanarySighting {
		return CanarySighting{LocationID: loc, LastSeenAt: now.Add(-ago)}
	}
	antenna := func(s ...CanarySighting) AntennaSightings {
		return AntennaSightings{Enabled: true, LocationID: &dock, Sightings: s}
	}
	state := func(a AntennaSightings, silentSince *time.Time) CanaryState {
		return JudgeCanaries([]AntennaSightings{a}, silentSince, now).Antennas[0].State
	}

	t.Run("state", func(t *testing.T) {
		assert.Equal(t, CanaryNone, state(antenna(), nil))
		assert.Equal(t, CanaryLive, state(antenna(seen(dock, 2*time.Second)), nil))
		assert.Equal(t, CanaryLive, state(antenna(seen(dock, CanarySilentAfter)), nil))
		assert.Equal(t, CanarySilent, state(antenna(seen(dock, CanarySilentAfter+time.Second)), nil))
		assert.Equal(t, CanaryNone, state(antenna(seen(dock, CanaryRecentWindow+time.Second)), nil))
	})

	t.Run("any one of the location's tags keeps the antenna live", func(t *testing.T) {
		assert.Equal(t, CanaryLive, state(antenna(seen(dock, time.Second), seen(dock, time.Hour)), nil))
	})

	t.Run("a silent reader says nothing about one antenna", func(t *testing.T) {
		since := now.Add(-10 * time.Minute)
		assert.Equal(t, CanaryUnknown, state(antenna(seen(dock, 12*time.Minute)), &since))
	})

	t.Run("an antenna that is off is never failed", func(t *testing.T) {
		a := antenna(seen(dock, time.Hour))
		a.Enabled = false
		assert.Equal(t, CanaryOff, state(a, nil))
		assert.False(t, JudgeCanaries([]AntennaSightings{a}, nil, now).AllSilent)
	})

	t.Run("another location's tag is a mismatch, not a canary", func(t *testing.T) {
		got := JudgeCanaries([]AntennaSightings{antenna(seen(yard, time.Minute))}, nil, now).Antennas[0]
		assert.Equal(t, CanaryNone, got.State)
		assert.Len(t, got.Mismatches, 1)

		old := JudgeCanaries([]AntennaSightings{antenna(seen(yard, 2*time.Hour))}, nil, now).Antennas[0]
		assert.Empty(t, old.Mismatches)
	})

	t.Run("an unmapped antenna reading a location tag is a mismatch", func(t *testing.T) {
		a := antenna(seen(dock, time.Second))
		a.LocationID = nil
		got := JudgeCanaries([]AntennaSightings{a}, nil, now).Antennas[0]
		assert.Equal(t, CanaryNone, got.State)
		assert.Len(t, got.Mismatches, 1)
	})

	t.Run("all silent needs every canary stopped", func(t *testing.T) {
		live, silent, none := antenna(seen(dock, time.Second)), antenna(seen(dock, time.Hour)), antenna()
		assert.False(t, JudgeCanaries([]AntennaSightings{live, silent}, nil, now).AllSilent)
		assert.True(t, JudgeCanaries([]AntennaSightings{silent, silent, none}, nil, now).AllSilent)
		assert.False(t, JudgeCanaries([]AntennaSightings{none}, nil, now).AllSilent)
	})
}
