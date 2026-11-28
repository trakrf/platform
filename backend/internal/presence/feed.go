package presence

import (
	"sync"
	"time"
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

	mu      sync.Mutex
	subs    map[int]map[chan Record]struct{}
	last    map[feedKey]time.Time
	pending map[feedKey]Record
}

func NewFeed(clock Clock, interval time.Duration) *Feed {
	return &Feed{
		clock:    clock,
		interval: interval,
		subs:     map[int]map[chan Record]struct{}{},
		last:     map[feedKey]time.Time{},
		pending:  map[feedKey]Record{},
	}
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
	f.sendLocked(k, f.clock.Now(), rec)
}

func (f *Feed) sendLocked(k feedKey, now time.Time, rec Record) {
	f.last[k] = now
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
				}
			}
		}
	}
}
