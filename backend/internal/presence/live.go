package presence

import (
	"math"
	"sort"
	"time"
)

// armFunc schedules an age-out check for one asset at one location after d.
// gen names the heard entry it was armed for; a check for an older entry is a
// no-op.
type armFunc func(d time.Duration, asset, loc int, gen uint64)

// tuneFunc resolves the tuning for one read.
type tuneFunc func(ObservedRead) Tuning

// heard is the asset × location machine: heard while a read has arrived
// within the location's age-out, aged out after. One timer is pending per
// entry at most; a read only moves the deadline.
type heard struct {
	last   time.Time // server receive time of the newest counted read
	ageOut time.Duration
	gen    uint64
}

// assetLive is the asset's live-room machine and its heard locations.
type assetLive struct {
	signal *Signal // for pass-through confidence; arbitrated assets use the arbiter's
	heard  map[int]*heard
	last   time.Time // newest counted read at any location
	stored *int
	placed bool   // unplaced → in room; false again once not heard anywhere
	rec    Record // the last record produced
}

// orgState is one org's live tier. Only its actor touches it. Transitions
// are pure apart from arm: (state, observation or tick, time) → (state, records).
type orgState struct {
	org    int
	assets map[int]*assetLive
	arm    armFunc
	gen    uint64
}

func newOrgState(org int, arm armFunc) *orgState {
	return &orgState{org: org, assets: map[int]*assetLive{}, arm: arm}
}

func (s *orgState) asset(id int) *assetLive {
	a, ok := s.assets[id]
	if !ok {
		a = &assetLive{signal: NewSignal(), heard: map[int]*heard{}}
		s.assets[id] = a
	}
	return a
}

// observedAt is the record time: the server receive time for BLE, whose
// gateway clocks are not comparable; the reader's clock for UHF, never later
// than receipt.
func observedAt(obs Observation, r ObservedRead) time.Time {
	if Technology(obs.DeviceType) == TechBLE || r.ReaderAt.IsZero() || r.ReaderAt.After(obs.ReceivedAt) {
		return obs.ReceivedAt
	}
	return r.ReaderAt
}

// candidate is what one observation says about an asset's live room.
type candidate struct {
	live Live
	at   time.Time
	tune Tuning
}

// observe folds one committed scan in and returns the records it changed.
func (s *orgState) observe(obs Observation, tune tuneFunc) []Record {
	arbitrated := obs.Live != nil
	cands := map[int]candidate{}
	var order []int
	now := obs.ReceivedAt
	for _, r := range obs.Reads {
		if r.LocationID == nil {
			continue
		}
		t := tune(r)
		a := s.asset(r.AssetID)
		if !a.signal.Add(r.ScanPointID, *r.LocationID, r.RSSI, now, t.Signal) {
			continue
		}
		s.hear(r.AssetID, a, *r.LocationID, now, t.AgeOut)
		if _, seen := cands[r.AssetID]; !seen {
			order = append(order, r.AssetID)
		}
		c := candidate{at: observedAt(obs, r), tune: t}
		if !arbitrated {
			c.live = passThrough(a.signal, *r.LocationID, now)
		}
		cands[r.AssetID] = c // the last read wins a pass-through
	}

	var out []Record
	for _, id := range order {
		a, c := s.assets[id], cands[id]
		src := SourceFixedReader
		if arbitrated {
			live, ok := obs.Live[id]
			if !ok {
				continue
			}
			c.live, src = live, SourceRSSIArbiter
		}
		if loc, ok := obs.Stored[id]; ok {
			a.stored = &loc
		}
		a.signal.Prune(now)
		if rec, changed := s.place(id, a, c.live, c.tune, src, c.at); changed {
			out = append(out, rec)
		}
	}
	// A stored location can change without a counted read (an arbiter decision
	// on a seed); it still reaches the map.
	for id, loc := range obs.Stored {
		a, ok := s.assets[id]
		if !ok || (a.stored != nil && *a.stored == loc) {
			continue
		}
		a.stored = &loc
		if !a.placed {
			continue
		}
		rec := a.rec
		rec.StoredLocationID, rec.ObservedAt = &loc, obs.ReceivedAt
		a.rec = rec
		out = append(out, rec)
	}
	return out
}

// passThrough is a fixed reader's live room: the read's own location, with its
// lead over the strongest other location heard in the window.
func passThrough(sig *Signal, loc int, now time.Time) Live {
	lv := sig.Levels(now)
	own, ok := lv[loc]
	if !ok { // below MinReads: the read still names the room
		return Live{LocationID: loc, LeadDB: math.Inf(1)}
	}
	delete(lv, loc)
	other, ok := Strongest(lv)
	if !ok {
		return Live{LocationID: loc, LeadDB: math.Inf(1)}
	}
	return Live{LocationID: loc, LeadDB: own.Mean - lv[other.LocationID].Mean, RunnerUp: other.LocationID}
}

// hear moves the heard machine for a counted read, arming its age-out if no
// check is pending.
func (s *orgState) hear(asset int, a *assetLive, loc int, now time.Time, ageOut time.Duration) {
	h, ok := a.heard[loc]
	if !ok {
		s.gen++
		h = &heard{gen: s.gen}
		a.heard[loc] = h
		s.arm(ageOut, asset, loc, h.gen)
	}
	h.last, h.ageOut = now, ageOut
	if now.After(a.last) {
		a.last = now
	}
}

// place moves the live-room machine and reports whether the record changed:
// a different room, a different alternate, a stored move, or placed again.
func (s *orgState) place(id int, a *assetLive, live Live, t Tuning, src Source, at time.Time) (Record, bool) {
	rec := Record{
		Kind:             KindPosition,
		OrgID:            s.org,
		AssetID:          id,
		ObservedAt:       at,
		Source:           src,
		LocationID:       live.LocationID,
		Confidence:       confidence(live.LeadDB, t.ConfidentLeadDB),
		StoredLocationID: a.stored,
	}
	if live.RunnerUp != 0 && live.LeadDB < t.UncertainLeadDB {
		alt := live.RunnerUp
		rec.AlternateLocationID = &alt
	}
	prev, wasPlaced := a.rec, a.placed
	a.rec, a.placed = rec, true
	changed := !wasPlaced || prev.LocationID != rec.LocationID ||
		!sameLoc(prev.AlternateLocationID, rec.AlternateLocationID) ||
		!sameLoc(prev.StoredLocationID, rec.StoredLocationID)
	return rec, changed
}

func confidence(lead, confident float64) float64 {
	if confident <= 0 || math.IsInf(lead, 1) {
		return 1
	}
	return math.Max(0, math.Min(1, lead/confident))
}

func sameLoc(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// expire is the age-out tick for one heard entry.
func (s *orgState) expire(asset, loc int, gen uint64, now time.Time) []Record {
	a, ok := s.assets[asset]
	if !ok {
		return nil
	}
	h, ok := a.heard[loc]
	if !ok || h.gen != gen {
		return nil
	}
	if deadline := h.last.Add(h.ageOut); now.Before(deadline) {
		s.arm(deadline.Sub(now), asset, loc, gen)
		return nil
	}
	delete(a.heard, loc)
	if !a.placed {
		return nil
	}
	// Heard nowhere any more: not heard, whichever location went last. The
	// arbiter's live room comes from its window, not from these entries, so it
	// can be a location that has already aged out.
	if len(a.heard) == 0 {
		last := a.last
		a.placed = false
		a.rec = Record{
			Kind:             KindNotHeard,
			OrgID:            s.org,
			AssetID:          asset,
			ObservedAt:       now,
			Source:           a.rec.Source,
			LocationID:       a.rec.LocationID,
			StoredLocationID: a.stored,
			LastHeardAt:      &last,
		}
		return []Record{a.rec}
	}
	if a.rec.LocationID != loc {
		return nil
	}
	next, _ := mostRecent(a.heard)
	rec := a.rec
	rec.LocationID, rec.Confidence, rec.AlternateLocationID, rec.ObservedAt = next, 0, nil, now
	a.rec = rec
	return []Record{rec}
}

func mostRecent(hs map[int]*heard) (int, bool) {
	best, ok := 0, false
	for loc, h := range hs {
		if !ok || h.last.After(hs[best].last) || (h.last.Equal(hs[best].last) && loc < best) {
			best, ok = loc, true
		}
	}
	return best, ok
}

// snapshot is every asset's last record, in asset order.
func (s *orgState) snapshot() []Record {
	out := make([]Record, 0, len(s.assets))
	for _, a := range s.assets {
		if a.rec.Kind != "" {
			out = append(out, a.rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AssetID < out[j].AssetID })
	return out
}
