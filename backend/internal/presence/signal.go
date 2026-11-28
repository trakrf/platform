// Package presence is the shared presence layer (ADR 0028): one signal model
// and one tuning model over every read, with separate decisions on top. Zone
// arbitration (stored history) reads its levels from Signal; the live tier
// (live room, confidence, not-heard) is the Engine in this package. Nothing
// here names a technology: BLE and UHF differ only in their tuning.
package presence

import (
	"math"
	"time"
)

// SignalTuning is the part of the tuning that shapes a scan point's level.
type SignalTuning struct {
	// Window is how far back a scan point's reads count toward its level.
	Window time.Duration
	// MinReads is how many reads a scan point needs in the window before it
	// counts at all. 0 and 1 both mean any read counts.
	MinReads int
	// FloorDBm, when set, rejects a read whose calibrated RSSI is below it.
	FloorDBm *int
	// OffsetDB is added to every raw RSSI from the scan point: it corrects
	// hardware bias (antenna gain, cable loss, reader power, gateway model).
	OffsetDB int
}

// usable reports whether a read has a real signal strength. RSSI is negative
// dBm, and 0 is the parser's "no usable RSSI" value: in a signed comparison it
// would beat every real read.
func usable(rssi int) bool { return rssi < 0 }

type sample struct {
	at  time.Time
	dbm int // calibrated
}

type point struct {
	location int
	tune     SignalTuning
	samples  []sample // oldest first
}

// Signal is one asset's calibrated reads, per scan point. It is not safe for
// concurrent use; its owner serializes access.
type Signal struct {
	points map[int]*point
}

func NewSignal() *Signal { return &Signal{points: map[int]*point{}} }

// Add records a read and reports whether it counts. A read with no usable RSSI,
// or one below the floor once calibrated, does not. A scan point that now maps
// to a different location starts over.
func (s *Signal) Add(scanPoint, location, rssi int, at time.Time, t SignalTuning) bool {
	if !usable(rssi) {
		return false
	}
	dbm := rssi + t.OffsetDB
	if t.FloorDBm != nil && dbm < *t.FloorDBm {
		return false
	}
	p, ok := s.points[scanPoint]
	if !ok || p.location != location {
		p = &point{location: location}
		s.points[scanPoint] = p
	}
	p.tune = t
	p.samples = append(p.samples, sample{at: at, dbm: dbm})
	return true
}

// first returns the index of p's first sample still in the window at now: one
// exactly a window old no longer counts.
func (p *point) first(now time.Time) int {
	cutoff := now.Add(-p.tune.Window)
	i := 0
	for i < len(p.samples) && !p.samples[i].at.After(cutoff) {
		i++
	}
	return i
}

// Prune drops reads that have left their window, and scan points left with none.
func (s *Signal) Prune(now time.Time) {
	for id, p := range s.points {
		p.samples = p.samples[p.first(now):]
		if len(p.samples) == 0 {
			delete(s.points, id)
		}
	}
}

// Empty reports whether no scan point holds a read.
func (s *Signal) Empty() bool { return len(s.points) == 0 }

// Clone returns an independent copy.
func (s *Signal) Clone() *Signal {
	c := &Signal{points: make(map[int]*point, len(s.points))}
	for id, p := range s.points {
		c.points[id] = &point{location: p.location, tune: p.tune, samples: append([]sample(nil), p.samples...)}
	}
	return c
}

// Level is a location's strength: the best window mean of its scan points.
type Level struct {
	Mean      float64
	ScanPoint int       // the scan point with that mean; ties go to the lower id
	Last      time.Time // newest read of any of its scan points
	Reads     int       // reads in the window across its counted scan points
}

// Levels returns each heard location's level at now. It does not prune.
func (s *Signal) Levels(now time.Time) map[int]Level {
	out := map[int]Level{}
	for id, p := range s.points {
		in := p.samples[p.first(now):]
		if len(in) == 0 || len(in) < p.tune.MinReads {
			continue
		}
		sum := 0
		for _, x := range in {
			sum += x.dbm
		}
		mean := float64(sum) / float64(len(in))
		cur, ok := out[p.location]
		if !ok || mean > cur.Mean || (mean == cur.Mean && id < cur.ScanPoint) {
			cur.Mean, cur.ScanPoint = mean, id
		}
		if newest := in[len(in)-1].at; newest.After(cur.Last) {
			cur.Last = newest
		}
		cur.Reads += len(in)
		out[p.location] = cur
	}
	return out
}

// Live is the strongest location and how far it leads the next one. LeadDB is
// +Inf when no other location is heard; RunnerUp is then 0.
type Live struct {
	LocationID int
	LeadDB     float64
	RunnerUp   int
}

// Strongest returns the strongest location of lv, before any margin or dwell
// rule. Ties go to the lower location id.
func Strongest(lv map[int]Level) (Live, bool) {
	best, second := 0, 0
	for loc, l := range lv {
		switch {
		case best == 0 || l.Mean > lv[best].Mean || (l.Mean == lv[best].Mean && loc < best):
			best, second = loc, best
		case second == 0 || l.Mean > lv[second].Mean || (l.Mean == lv[second].Mean && loc < second):
			second = loc
		}
	}
	if best == 0 {
		return Live{}, false
	}
	if second == 0 {
		return Live{LocationID: best, LeadDB: math.Inf(1)}, true
	}
	return Live{LocationID: best, LeadDB: lv[best].Mean - lv[second].Mean, RunnerUp: second}, true
}
