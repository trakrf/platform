package presence

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pos(org, asset, loc int) Record {
	return Record{Kind: KindPosition, OrgID: org, AssetID: asset, LocationID: loc}
}

func drain(ch <-chan Record) []Record {
	var out []Record
	for {
		select {
		case r := <-ch:
			out = append(out, r)
		default:
			return out
		}
	}
}

func TestFeed_ThrottlesPerAssetAndKeepsTheLatest(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, time.Second)
	ch, cancel := f.Subscribe(1)
	defer cancel()

	f.Publish(pos(1, 100, 5))
	f.Publish(pos(1, 100, 6))
	f.Publish(pos(1, 100, 7))
	f.Publish(pos(1, 200, 5)) // another asset is not held back
	assert.Equal(t, []Record{pos(1, 100, 5), pos(1, 200, 5)}, drain(ch))

	clk.Advance(999 * time.Millisecond)
	assert.Empty(t, drain(ch))
	clk.Advance(time.Millisecond)
	assert.Equal(t, []Record{pos(1, 100, 7)}, drain(ch), "trailing edge: only the latest")

	clk.Advance(2 * time.Second)
	f.Publish(pos(1, 100, 8))
	assert.Equal(t, []Record{pos(1, 100, 8)}, drain(ch), "quiet for a second: straight through")
}

// A room that flips and flips back inside one interval leaves the latest held
// record identical to the last one sent: nothing changed for a subscriber, so
// nothing is sent. Portal-centre capture, 2026-11-28 (three UHF tags between
// two antennas, 5.5 min): 716 of the feed's 979 records, 73%, were such repeats.
func TestFeed_SkipsAHeldRecordThatMatchesTheLastSent(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, time.Second)
	ch, cancel := f.Subscribe(1)
	defer cancel()

	f.Publish(pos(1, 100, 5))
	f.Publish(pos(1, 100, 6))
	f.Publish(pos(1, 100, 5)) // back where it was
	assert.Len(t, drain(ch), 1)

	clk.Advance(time.Second)
	assert.Empty(t, drain(ch), "the held record matches what was sent")

	f.Publish(pos(1, 100, 6))
	assert.Equal(t, []Record{pos(1, 100, 6)}, drain(ch), "quiet since the last send, and a real change: straight through")

	moved := pos(1, 100, 6)
	moved.StoredLocationID = ip(6)
	f.Publish(moved)
	clk.Advance(time.Second)
	assert.Equal(t, []Record{moved}, drain(ch), "a stored move is a change")

	gone := Record{Kind: KindNotHeard, OrgID: 1, AssetID: 100, LocationID: 6, StoredLocationID: ip(6)}
	f.Publish(gone)
	clk.Advance(time.Second)
	assert.Equal(t, []Record{gone}, drain(ch), "not heard is a change of kind")
}

func TestFeed_IsPerOrg_AndCancelUnsubscribes(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, time.Second)
	ch1, cancel1 := f.Subscribe(1)
	ch2, cancel2 := f.Subscribe(2)
	defer cancel2()

	f.Publish(pos(2, 100, 5))
	assert.Empty(t, drain(ch1))
	assert.Len(t, drain(ch2), 1)

	cancel1()
	cancel1() // idempotent
	f.Publish(pos(1, 300, 5))
	assert.Empty(t, drain(ch1))
}

// Every record that leaves the throttle is logged once, at Info: what a map
// subscriber received and when, so a hand-timed walk can be scored.
func TestFeed_LogsEachSentRecord(t *testing.T) {
	clk := newFakeClock()
	var buf bytes.Buffer
	f := NewFeed(clk, time.Second).WithLog(zerolog.New(&buf))

	alt := 6
	rec := pos(1, 100, 5)
	rec.AlternateLocationID, rec.Confidence, rec.Source, rec.ObservedAt = &alt, 0.25, SourceRSSIArbiter, at(0)
	f.Publish(rec)
	f.Publish(pos(1, 100, 7)) // held by the throttle: not sent, not logged

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 1)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &m))
	assert.Equal(t, "info", m["level"])
	assert.Equal(t, "live record sent", m["message"])
	assert.EqualValues(t, 100, m["asset_id"])
	assert.EqualValues(t, 5, m["location_id"])
	assert.EqualValues(t, 6, m["alternate_location_id"])
	assert.Equal(t, "rssi_arbiter", m["source"])
	assert.Equal(t, "position", m["kind"])

	clk.Advance(time.Second)
	assert.Contains(t, buf.String(), `"location_id":7`, "the held record is logged when it is sent")
}

func TestFeed_SlowSubscriberDropsInsteadOfBlocking(t *testing.T) {
	clk := newFakeClock()
	f := NewFeed(clk, 0)
	ch, cancel := f.Subscribe(1)
	defer cancel()
	for i := 0; i < subscriberBuffer+10; i++ {
		f.Publish(pos(1, i, 5))
	}
	assert.Len(t, drain(ch), subscriberBuffer)
}
