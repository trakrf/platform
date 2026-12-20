// Package arbitration decides which location an asset is at when several
// gateways hear it at once: the strongest one, with a margin and a dwell so the
// answer does not flap. Without it the first gateway message of each minute
// sets the stored location, which is a race, not a measurement.
//
// It is keyed by scan point and knows nothing about device types; the caller
// decides which reads are arbitrated (Config.Enabled).
package arbitration

import (
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/trakrf/platform/backend/internal/presence"
)

// beats reports whether a is stronger than b by at least margin dB. Closer to
// zero is stronger, so compare signed: beats(-40, -50, 6) is true.
func beats(a, b float64, margin int) bool { return a >= b+float64(margin) }

// Read is one resolved read. At is the server receive time: every gateway's
// reads are judged on one clock. Tune is the scan point's resolved signal
// tuning (ADR 0028); a zero Window means Config.Window.
type Read struct {
	AssetID, ScanPointID int
	LocationID           *int
	RSSI                 int
	At                   time.Time
	Tune                 presence.SignalTuning
}

// Seed is an asset's last stored location, for an asset the arbiter holds no
// state for (a restart, or one idle long enough to be evicted). LastSeen is
// when that location was stored; zero means unknown.
type Seed struct {
	LocationID int
	LastSeen   time.Time
}

// Assignment is where an asset is after a message. ScanPointID is the strongest
// scan point of that location, or 0 while a seeded location has not been heard
// since the seed. Switched is true when this message changed the location,
// including an asset's first assignment. Live is the strongest location before
// any rule (the live tier, ADR 0028), or nil when the asset has no usable read
// in the window.
type Assignment struct {
	AssetID, LocationID, ScanPointID int
	Switched                         bool
	Live                             *presence.Live
}

// Result is the outcome of one message. Pass it to Apply once the scan has
// committed; dropping it leaves the arbiter as it was.
type Result struct {
	Assignments map[int]Assignment
	org         int
	next        map[int]*assetState
	now         time.Time
}

type stateKey struct{ org, asset int }

type assetState struct {
	signal       *presence.Signal // calibrated reads per scan point
	location     int              // assigned location; 0 = none
	scanPoint    int              // its strongest scan point; 0 = not yet heard
	lastHeard    time.Time        // location last heard, assigned or seeded
	lastLevel    float64          // location's level when last heard
	hasLastLevel bool             // false for a seed not yet heard
	challenger   int              // location leading by the margin; 0 = none
	leadSince    time.Time
	prevLocation int       // location assigned before this one; 0 = none
	leftAt       time.Time // when the asset left prevLocation
	lastRead     time.Time
}

func (s *assetState) clone() *assetState {
	c := *s
	c.signal = s.signal.Clone()
	return &c
}

// Arbiter holds per-asset arbitration state. It is safe for concurrent use.
type Arbiter struct {
	cfg       Config
	mu        sync.Mutex
	states    map[stateKey]*assetState
	lastSweep time.Time
}

func New(cfg Config) *Arbiter {
	return &Arbiter{cfg: cfg, states: map[stateKey]*assetState{}}
}

// NeedsSeed returns the assets, of those given, the arbiter holds no state for.
func (a *Arbiter) NeedsSeed(org int, assetIDs []int) []int {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []int
	seen := map[int]bool{}
	for _, id := range assetIDs {
		if _, ok := a.states[stateKey{org, id}]; !ok && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Evaluate folds one message's reads into copies of the assets' state, in time
// order, and returns each asset's assignment. It changes nothing until Apply.
// An asset with no usable read and no prior or seeded location gets no
// assignment.
func (a *Arbiter) Evaluate(org int, reads []Read, seeds map[int]Seed) Result {
	ordered := append([]Read(nil), reads...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].At.Before(ordered[j].At) })

	res := Result{Assignments: map[int]Assignment{}, org: org, next: map[int]*assetState{}}
	a.mu.Lock()
	for _, r := range ordered {
		if _, ok := res.next[r.AssetID]; ok {
			continue
		}
		if st, ok := a.states[stateKey{org, r.AssetID}]; ok {
			res.next[r.AssetID] = st.clone()
			continue
		}
		st := &assetState{signal: presence.NewSignal()}
		if s, ok := seeds[r.AssetID]; ok && s.LocationID != 0 {
			// Heard when it was stored, so a row from days ago is already past
			// Silence. Never later than this read, and the read's time when the
			// row's is unknown.
			st.location, st.lastHeard = s.LocationID, r.At
			if !s.LastSeen.IsZero() && s.LastSeen.Before(r.At) {
				st.lastHeard = s.LastSeen
			}
		}
		res.next[r.AssetID] = st
	}
	a.mu.Unlock()

	switched := map[int]bool{}
	for _, r := range ordered {
		st := res.next[r.AssetID]
		if r.At.After(st.lastRead) {
			st.lastRead = r.At
		}
		if r.At.After(res.now) {
			res.now = r.At
		}
		if r.LocationID == nil {
			continue
		}
		tune := r.Tune
		if tune.Window <= 0 {
			tune.Window = a.cfg.Window
		}
		// Add rejects a read with no usable RSSI, or one under the floor.
		if !st.signal.Add(r.ScanPointID, *r.LocationID, r.RSSI, r.At, tune) {
			continue
		}
		if a.decide(st, r.At) {
			switched[r.AssetID] = true
		}
	}

	for id, st := range res.next {
		if st.location == 0 {
			continue
		}
		asg := Assignment{AssetID: id, LocationID: st.location, ScanPointID: st.scanPoint, Switched: switched[id]}
		if live, ok := presence.Strongest(st.signal.Levels(st.lastRead)); ok {
			asg.Live = &live
		}
		res.Assignments[id] = asg
	}
	return res
}

// levels prunes reads that have left their window and returns each heard
// location's level: the shared signal model (ADR 0028).
func (a *Arbiter) levels(st *assetState, now time.Time) map[int]presence.Level {
	st.signal.Prune(now)
	return st.signal.Levels(now)
}

// decide applies the rules at time now and reports whether the location changed.
func (a *Arbiter) decide(st *assetState, now time.Time) bool {
	lv := a.levels(st, now)

	// The strongest location other than the assigned one.
	challenger, best := 0, presence.Level{}
	for loc, l := range lv {
		if loc == st.location {
			continue
		}
		if challenger == 0 || l.Mean > best.Mean || (l.Mean == best.Mean && loc < challenger) {
			challenger, best = loc, l
		}
	}

	if st.location == 0 {
		if challenger == 0 {
			return false
		}
		a.assign(st, challenger, best.ScanPoint, now)
		st.lastLevel, st.hasLastLevel = best.Mean, true
		return true
	}

	inc, heard := lv[st.location]
	if heard {
		st.scanPoint, st.lastHeard = inc.ScanPoint, inc.Last
		st.lastLevel, st.hasLastLevel = inc.Mean, true
	}
	if challenger == 0 {
		st.challenger = 0
		return false
	}

	// Going straight back to the location just left is how a still asset at a
	// boundary looks: two rooms hear it about equally, and each gateway's
	// routine report gaps hand it back and forth. A walk does not go straight
	// back. So a return holds its lead for ReturnDwell, and a gap alone never
	// sends the asset back.
	returning := a.cfg.ReturnWindow > 0 && challenger == st.prevLocation && now.Sub(st.leftAt) < a.cfg.ReturnWindow

	// Unheard is not gone: a gateway can skip a tag it hears well for minutes.
	// The unheard location yields at once only to one heard about as strongly as
	// it last was, which means the asset turned up somewhere comparable. Anything
	// weaker waits out Silence. A seed has no level, and counts as heard when
	// its row was stored, so a restart never hands a recently heard asset to
	// whichever gateway happens to publish first.
	if !heard {
		st.challenger = 0
		if now.Sub(st.lastHeard) >= a.cfg.Silence ||
			(!returning && st.hasLastLevel && beats(best.Mean, st.lastLevel, -a.cfg.MarginDB)) {
			a.assign(st, challenger, best.ScanPoint, now)
			st.lastLevel, st.hasLastLevel = best.Mean, true
			return true
		}
		return false
	}

	if !beats(best.Mean, inc.Mean, a.cfg.MarginDB) {
		st.challenger = 0
		return false
	}
	if st.challenger != challenger {
		st.challenger, st.leadSince = challenger, now
	}
	dwell := a.cfg.Dwell
	if returning {
		dwell = a.cfg.ReturnDwell
	}
	if now.Sub(st.leadSince) >= dwell {
		a.assign(st, challenger, best.ScanPoint, now)
		st.lastLevel, st.hasLastLevel = best.Mean, true
		return true
	}
	return false
}

// assign makes location the asset's, heard now from scanPoint.
func (a *Arbiter) assign(st *assetState, location, scanPoint int, now time.Time) {
	if st.location != 0 && st.location != location {
		st.prevLocation, st.leftAt = st.location, now
	}
	st.location, st.scanPoint, st.lastHeard = location, scanPoint, now
	st.challenger = 0
}

// Apply commits a Result. It also evicts assets with no read at all for
// Silence: by then a re-seed from the stored location decides exactly as their
// state would have.
func (a *Arbiter) Apply(res Result) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, st := range res.next {
		a.states[stateKey{res.org, id}] = st
	}
	if res.now.Sub(a.lastSweep) < a.cfg.Window {
		return
	}
	a.lastSweep = res.now
	maps.DeleteFunc(a.states, func(_ stateKey, st *assetState) bool {
		return res.now.Sub(st.lastRead) > a.cfg.Silence
	})
}

// Len is the number of assets held, for the state gauge.
func (a *Arbiter) Len() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.states)
}
