package presence

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
)

const (
	tOrg   = 7
	tAsset = 100
	dock   = 1
	office = 2
)

type armed struct {
	d          time.Duration
	asset, loc int
	gen        uint64
}

type harness struct {
	st   *orgState
	arms []armed
	tune Tuning
}

func newHarness() *harness {
	h := &harness{tune: System(10*time.Second, 6)}
	h.st = newOrgState(tOrg, func(d time.Duration, asset, loc int, gen uint64) {
		h.arms = append(h.arms, armed{d, asset, loc, gen})
	})
	return h
}

func (h *harness) observe(obs Observation) []Record {
	obs.OrgID = tOrg
	return h.st.observe(obs, func(ObservedRead) Tuning { return h.tune })
}

func ble(ms int, reads ...ObservedRead) Observation {
	return Observation{DeviceType: scandevice.DeviceTypeGLS10, ReceivedAt: at(ms), Reads: reads}
}

func read(loc, rssi int) ObservedRead {
	return ObservedRead{AssetID: tAsset, ScanPointID: 10 + loc, LocationID: ip(loc), RSSI: rssi}
}

func withLive(obs Observation, live Live, stored int) Observation {
	obs.Live = map[int]Live{tAsset: live}
	obs.Stored = map[int]int{tAsset: stored}
	return obs
}

func TestLive_ArbitratedFirstSightingEmitsAPosition(t *testing.T) {
	h := newHarness()
	got := h.observe(withLive(ble(0, read(dock, -60)), Live{LocationID: dock, LeadDB: 8, RunnerUp: office}, dock))
	require.Len(t, got, 1)
	r := got[0]
	assert.Equal(t, KindPosition, r.Kind)
	assert.Equal(t, SourceRSSIArbiter, r.Source)
	assert.Equal(t, tAsset, r.AssetID)
	assert.Equal(t, tOrg, r.OrgID)
	assert.Equal(t, dock, r.LocationID)
	assert.Equal(t, 1.0, r.Confidence, "an 8 dB lead is past the 6 dB confident lead")
	assert.Nil(t, r.AlternateLocationID)
	assert.Equal(t, ip(dock), r.StoredLocationID)
	assert.Equal(t, at(0), r.ObservedAt, "BLE is judged on the server clock")
	require.Len(t, h.arms, 1, "the heard machine armed its age-out")
	assert.Equal(t, armed{60 * time.Second, tAsset, dock, h.arms[0].gen}, h.arms[0])
}

func TestLive_SameRoomEmitsNothing_AConfidenceWiggleIsNotAChange(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))
	assert.Empty(t, h.observe(withLive(ble(1000, read(dock, -61)), Live{LocationID: dock, LeadDB: 7}, dock)))
	assert.Len(t, h.arms, 1, "a heard location's timer is not re-armed on every read")
}

func TestLive_RoomChangeEmitsBeforeTheStoredRoomMoves(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))
	got := h.observe(withLive(ble(1000, read(office, -52)), Live{LocationID: office, LeadDB: 4.5, RunnerUp: dock}, dock))
	require.Len(t, got, 1)
	assert.Equal(t, office, got[0].LocationID)
	assert.Equal(t, 0.75, got[0].Confidence)
	assert.Equal(t, ip(dock), got[0].StoredLocationID, "live leads, stored is strict")
	assert.Nil(t, got[0].AlternateLocationID, "4.5 dB is not under the 3 dB uncertainty threshold")
}

func TestLive_UncertainLeadNamesTheAlternate(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))
	got := h.observe(withLive(ble(1000, read(office, -59)), Live{LocationID: dock, LeadDB: 1, RunnerUp: office}, dock))
	require.Len(t, got, 1, "turning uncertain is a change")
	assert.Equal(t, ip(office), got[0].AlternateLocationID)
}

func TestLive_StoredMoveIsAChange(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(office, -50)), Live{LocationID: office, LeadDB: 8}, dock))
	got := h.observe(withLive(ble(6000, read(office, -50)), Live{LocationID: office, LeadDB: 8}, office))
	require.Len(t, got, 1)
	assert.Equal(t, ip(office), got[0].StoredLocationID)
}

func TestLive_UnusableReadsProduceNothing(t *testing.T) {
	h := newHarness()
	assert.Empty(t, h.observe(ble(0, read(dock, 0))))
	assert.Empty(t, h.arms)
	assert.Empty(t, h.st.snapshot())
}

func TestLive_FixedReaderPassesThrough(t *testing.T) {
	h := newHarness()
	h.tune.Signal.Window = 5 * time.Second
	uhf := func(ms, loc, rssi int, readerMs int) Observation {
		r := read(loc, rssi)
		r.ReaderAt = at(readerMs)
		return Observation{DeviceType: scandevice.DeviceTypeCS463, ReceivedAt: at(ms), Reads: []ObservedRead{r}, Stored: map[int]int{tAsset: loc}}
	}
	got := h.observe(uhf(1000, dock, -55, 400))
	require.Len(t, got, 1)
	assert.Equal(t, SourceFixedReader, got[0].Source)
	assert.Equal(t, dock, got[0].LocationID)
	assert.Equal(t, 1.0, got[0].Confidence, "the only location heard")
	assert.Equal(t, at(400), got[0].ObservedAt, "UHF uses the reader's clock")

	got = h.observe(uhf(2000, office, -65, 9000))
	require.Len(t, got, 1, "the read's room, even though the dock is louder")
	assert.Equal(t, office, got[0].LocationID)
	assert.Zero(t, got[0].Confidence, "it trails the dock by 10 dB")
	assert.Equal(t, ip(dock), got[0].AlternateLocationID)
	assert.Equal(t, at(2000), got[0].ObservedAt, "a reader clock ahead of the server is capped")
}

func expire(h *harness, a armed, ms int) []Record {
	return h.st.expire(a.asset, a.loc, a.gen, at(ms))
}

func TestLive_AgeOutOfTheLastHeardLocationIsNotHeard(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))
	h.observe(withLive(ble(30_000, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))

	// The timer was armed at 0 for 60 s; a read at 30 s pushed the deadline out,
	// so the first firing re-arms for the rest instead of ageing out.
	assert.Empty(t, expire(h, h.arms[0], 60_000))
	require.Len(t, h.arms, 2)
	assert.Equal(t, 30*time.Second, h.arms[1].d)

	got := expire(h, h.arms[1], 90_000)
	require.Len(t, got, 1)
	assert.Equal(t, KindNotHeard, got[0].Kind)
	assert.Equal(t, dock, got[0].LocationID)
	assert.Equal(t, at(30_000), *got[0].LastHeardAt)
	assert.Equal(t, at(90_000), got[0].ObservedAt)
	assert.Equal(t, ip(dock), got[0].StoredLocationID)

	snap := h.st.snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, KindNotHeard, snap[0].Kind)

	got = h.observe(withLive(ble(95_000, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))
	require.Len(t, got, 1, "heard again is a change")
	assert.Equal(t, KindPosition, got[0].Kind)
}

func TestLive_AgeOutOfTheLiveRoomFallsBackToAnotherHeardRoom(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(office, -70)), Live{LocationID: office, LeadDB: 8}, office))
	h.observe(withLive(ble(20_000, read(dock, -50)), Live{LocationID: dock, LeadDB: 8}, office))
	h.observe(withLive(ble(50_000, read(office, -70)), Live{LocationID: office, LeadDB: 8}, office))
	// office was heard last; the dock ages out at 80 s and the live room is
	// already office, so nothing is said.
	var dockArm armed
	for _, a := range h.arms {
		if a.loc == dock {
			dockArm = a
		}
	}
	assert.Empty(t, expire(h, dockArm, 80_000))

	// Now the dock is live and office ages out: the dock is still heard.
	h2 := newHarness()
	h2.observe(withLive(ble(0, read(office, -50)), Live{LocationID: office, LeadDB: 8}, office))
	h2.observe(withLive(ble(30_000, read(dock, -50)), Live{LocationID: office, LeadDB: 2, RunnerUp: dock}, office))
	got := expire(h2, h2.arms[0], 60_000)
	require.Len(t, got, 1)
	assert.Equal(t, KindPosition, got[0].Kind)
	assert.Equal(t, dock, got[0].LocationID)
	assert.Zero(t, got[0].Confidence, "no live evidence for it, only that it is still heard")
}

// The arbiter's live room comes from its 10 s window, not from the heard
// entries, so with an age-out shorter than the window (a 2 s presence output)
// the live room can be a location no longer heard. When the last heard location
// then ages out, the asset is not heard anywhere and must say so; otherwise it
// stays in the live room for ever.
func TestLive_LastHeardLocationAgeingOutIsNotHeardEvenWhenItIsNotTheLiveRoom(t *testing.T) {
	h, observe := shortDockAgeOut()

	observe(withLive(ble(0, read(dock, -50)), Live{LocationID: dock, LeadDB: 8}, dock))
	got := expire(h, h.arms[0], 2000)
	require.Len(t, got, 1)
	require.Equal(t, KindNotHeard, got[0].Kind)

	// Office is heard; the arbiter's window still holds the dock's reads.
	got = observe(withLive(ble(3000, read(office, -70)), Live{LocationID: dock, LeadDB: 20, RunnerUp: office}, dock))
	require.Len(t, got, 1)
	require.Equal(t, KindPosition, got[0].Kind)
	require.Equal(t, dock, got[0].LocationID)

	got = expire(h, h.arms[1], 63_000) // the office: not the live room
	require.Len(t, got, 1, "nothing is heard any more")
	assert.Equal(t, KindNotHeard, got[0].Kind)
	assert.Equal(t, dock, got[0].LocationID, "the last live room")
	assert.Equal(t, at(3000), *got[0].LastHeardAt)
	assert.Equal(t, KindNotHeard, h.st.snapshot()[0].Kind)
}

// shortDockAgeOut is a harness whose dock has a presence output's 2 s age-out.
func shortDockAgeOut() (*harness, func(Observation) []Record) {
	h := newHarness()
	tune := func(r ObservedRead) Tuning {
		t := h.tune
		if *r.LocationID == dock {
			t.AgeOut = 2 * time.Second
		}
		return t
	}
	return h, func(obs Observation) []Record {
		obs.OrgID = tOrg
		return h.st.observe(obs, tune)
	}
}

// With different age-outs, the location that expires last is not always the
// one heard last; not heard names the newest read anywhere.
func TestLive_NotHeardCarriesTheLastReadAnywhere(t *testing.T) {
	h, observe := shortDockAgeOut()

	observe(withLive(ble(0, read(dock, -50)), Live{LocationID: dock, LeadDB: 8}, dock))
	got := expire(h, h.arms[0], 2000)
	require.Len(t, got, 1)
	require.Equal(t, KindNotHeard, got[0].Kind)

	// Office is heard; the arbiter's window still holds the dock's reads.
	got = observe(withLive(ble(3000, read(office, -70)), Live{LocationID: dock, LeadDB: 20, RunnerUp: office}, dock))
	require.Len(t, got, 1)
	require.Equal(t, KindPosition, got[0].Kind)
	require.Equal(t, dock, got[0].LocationID)

	// The dock is heard once more, then ages out (2 s) long before the office
	// (60 s): the office entry is the one that expires last, but the dock was
	// heard more recently.
	observe(withLive(ble(10_000, read(dock, -50)), Live{LocationID: dock, LeadDB: 20, RunnerUp: office}, dock))
	got = expire(h, h.arms[2], 12_000)
	require.Len(t, got, 1)
	assert.Equal(t, office, got[0].LocationID, "the live room aged out; the office is still heard")

	got = expire(h, h.arms[1], 63_000)
	require.Len(t, got, 1, "nothing is heard any more")
	assert.Equal(t, KindNotHeard, got[0].Kind)
	assert.Equal(t, office, got[0].LocationID, "the last live room")
	assert.Equal(t, at(10_000), *got[0].LastHeardAt, "the dock was heard last, though the office expired last")
	assert.Equal(t, KindNotHeard, h.st.snapshot()[0].Kind)
}

func TestLive_StaleTimerIsANoOp(t *testing.T) {
	h := newHarness()
	h.observe(withLive(ble(0, read(dock, -60)), Live{LocationID: dock, LeadDB: 8}, dock))
	stale := h.arms[0]
	stale.gen++
	assert.Empty(t, expire(h, stale, 60_000))
	assert.Empty(t, h.st.expire(999, dock, 1, at(60_000)), "unknown asset")
}

func TestRecord_JSONReservesTheCoordinateFields(t *testing.T) {
	raw, err := json.Marshal(Record{Kind: KindPosition, AssetID: 1, LocationID: 2, Source: SourceRSSIArbiter, ObservedAt: t0})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	for _, k := range []string{"kind", "asset_id", "observed_at", "source", "location_id", "confidence", "stored_location_id"} {
		assert.Contains(t, m, k)
	}
	for _, k := range []string{"x_m", "y_m", "accuracy_m", "map_location_id", "alternate_location_id", "last_heard_at", "org_id"} {
		assert.NotContains(t, m, k, "unset optional fields are omitted")
	}
	x := 1.5
	raw, _ = json.Marshal(Record{XM: &x, YM: &x, AccuracyM: &x, MapLocationID: ip(3)})
	assert.Contains(t, string(raw), `"x_m":1.5`)
	assert.Contains(t, string(raw), `"map_location_id":3`)
}
