package presence

import (
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// subscriberBuffer bounds a subscriber's queue. A client that cannot keep up
// loses records rather than stalling the engine; it can always re-snapshot.
const subscriberBuffer = 256

// Clock is the engine's time source, injectable so tests fire timers by hand.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func())
}

// RealClock is the wall clock.
type RealClock struct{}

func (RealClock) Now() time.Time                      { return time.Now() }
func (RealClock) AfterFunc(d time.Duration, f func()) { time.AfterFunc(d, f) }

type feedKey struct{ org, asset int }

// Feed is the in-process change feed: it delivers records to an org's
// subscribers and throttles each asset to one record per interval, keeping the
// latest. It decides nothing about what changed; producers do. Single-replica,
// like the engine. Safe for concurrent use.
type Feed struct {
	clock    Clock
	interval time.Duration
	log      zerolog.Logger // Nop unless WithLog

	mu      sync.Mutex
	subs    map[int]map[chan Record]struct{}
	last    map[feedKey]time.Time
	sent    map[feedKey]Record // the last record sent per asset
	pending map[feedKey]Record
}

func NewFeed(clock Clock, interval time.Duration) *Feed {
	return &Feed{
		clock:    clock,
		interval: interval,
		log:      zerolog.Nop(),
		subs:     map[int]map[chan Record]struct{}{},
		last:     map[feedKey]time.Time{},
		sent:     map[feedKey]Record{},
		pending:  map[feedKey]Record{},
	}
}

// WithLog logs every record the feed sends, at Info: one line per asset per
// interval at most, and only on a change, so it is cheap. It is the record of
// what a subscriber received and when, which a hand-timed walk is scored
// against. Call it before use.
func (f *Feed) WithLog(l zerolog.Logger) *Feed {
	f.log = l
	return f
}

// Subscribe registers for an org's records. cancel is idempotent; the channel
// is never closed.
func (f *Feed) Subscribe(org int) (<-chan Record, func()) {
	ch := make(chan Record, subscriberBuffer)
	f.mu.Lock()
	if f.subs[org] == nil {
		f.subs[org] = map[chan Record]struct{}{}
	}
	f.subs[org][ch] = struct{}{}
	f.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			f.mu.Lock()
			delete(f.subs[org], ch)
			if len(f.subs[org]) == 0 {
				delete(f.subs, org)
			}
			f.mu.Unlock()
		})
	}
}

// Publish delivers rec now, or, if its asset had a record less than an interval
// ago, once the interval is up: only the latest held record goes then.
func (f *Feed) Publish(rec Record) {
	k := feedKey{rec.OrgID, rec.AssetID}
	now := f.clock.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, held := f.pending[k]; held {
		f.pending[k] = rec
		return
	}
	if last, ok := f.last[k]; ok && now.Sub(last) < f.interval {
		f.pending[k] = rec
		f.clock.AfterFunc(last.Add(f.interval).Sub(now), func() { f.flush(k) })
		return
	}
	f.sendLocked(k, now, rec)
}

func (f *Feed) flush(k feedKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.pending[k]
	if !ok {
		return
	}
	delete(f.pending, k)
	// The room flipped and flipped back while held: nothing changed for a
	// subscriber. The interval is not restarted, so the next change goes
	// straight through.
	if prev, sent := f.sent[k]; sent && sameState(prev, rec) {
		return
	}
	f.sendLocked(k, f.clock.Now(), rec)
}

// sameState reports whether two records say the same thing to a subscriber:
// the same kind, live room, alternate and stored room. Confidence and times are
// not a change; producers do not emit on them either.
func sameState(a, b Record) bool {
	return a.Kind == b.Kind && a.LocationID == b.LocationID &&
		sameLoc(a.AlternateLocationID, b.AlternateLocationID) &&
		sameLoc(a.StoredLocationID, b.StoredLocationID)
}

func (f *Feed) sendLocked(k feedKey, now time.Time, rec Record) {
	f.last[k] = now
	f.sent[k] = rec
	ev := f.log.Info().
		Int("org_id", rec.OrgID).Int("asset_id", rec.AssetID).
		Str("kind", string(rec.Kind)).Str("source", string(rec.Source)).
		Int("location_id", rec.LocationID).Float64("confidence", rec.Confidence).
		Time("observed_at", rec.ObservedAt)
	if rec.AlternateLocationID != nil {
		ev = ev.Int("alternate_location_id", *rec.AlternateLocationID)
	}
	if rec.StoredLocationID != nil {
		ev = ev.Int("stored_location_id", *rec.StoredLocationID)
	}
	ev.Msg("live record sent")
	for ch := range f.subs[k.org] {
		select {
		case ch <- rec:
		default: // slow subscriber
		}
	}
	// Forget quiet assets now and then, so the map tracks active ones only.
	if len(f.last) > 4096 {
		for key, t := range f.last {
			if now.Sub(t) >= f.interval {
				if _, held := f.pending[key]; !held {
					delete(f.last, key)
					delete(f.sent, key)
				}
			}
		}
	}
}
