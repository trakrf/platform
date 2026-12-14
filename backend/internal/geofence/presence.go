package geofence

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/models/outputdevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

// driveFunc drives one output and records the drive; Engine.drive satisfies
// it. It reports whether the drive succeeded.
type driveFunc func(ctx context.Context, orgID int, dev outputdevice.OutputDevice, on bool, offAfter int, at time.Time, cause storage.DriveCause, alarmID *int64) bool

// presence drives presence-mode outputs (TRA-943/TRA-950). Each output, while a
// member tag is present, holds a single per-output timer set to the output's
// age-out and reset on every qualifying read. The ON edge fires on the 0->1
// transition (first read after the output is idle); the OFF edge fires when the
// timer expires — i.e. no member has been read for age-out — at which point the
// output is driven off and forgotten.
//
// This is the level/presence archetype: RFID emits no "tag left" event, so the
// departure is *defined* by the age-out. Using a per-output timer (rather than a
// periodic sweep) makes age-out the single knob: OFF fires exactly age-out after
// the last read, with no added poll latency.
type presence struct {
	mu      sync.Mutex
	outputs map[string]*presenceOutput // "org:outputID" -> state
	closed  bool

	drive driveFunc
	log   zerolog.Logger

	// afterFunc schedules f to run after d; *time.Timer satisfies the return.
	// Injectable so tests fire timers deterministically instead of sleeping.
	afterFunc func(d time.Duration, f func()) timerHandle
}

// timerHandle is the subset of *time.Timer the presence tracker uses.
type timerHandle interface {
	Stop() bool
}

type presenceOutput struct {
	orgID int                       // so the age-out OFF is recorded under its org
	dev   outputdevice.OutputDevice // snapshot, so the timer can drive OFF later
	timer timerHandle
	// gen increments on every observe; the timer callback captures the gen it was
	// scheduled with and no-ops if a newer read has since rescheduled (guards the
	// timer-fire vs concurrent-observe race).
	gen uint64
	// wanted is set once the engine has tried to drive this output on (not for
	// a startup-grace baseline). attemptAt is the read time of the last ON sent,
	// whatever its result, and lastOK is that result. fails counts failed ONs in
	// a row: the first is retried on the next read, later ones after
	// presenceRetryEvery. delivered is set once any of this output's ONs has
	// worked; until then alarmID, the edge's fire, rides each retry.
	wanted    bool
	attemptAt time.Time
	lastOK    bool
	fails     int
	delivered bool
	alarmID   *int64
	// savedAt and savedOK are the last ON whose row was written, zero if none
	// was. A re-ON is compared with these, not with lastOK, so a row that failed
	// to write is tried again on the next re-ON.
	savedAt time.Time
	savedOK bool
}

// presenceRefreshEvery is how often a held presence output's ON is re-sent
// (TRA-1138). Every ON carries the reader's on-time (readerrpc.GpoDefaultOn,
// 30 s), and the device turns itself off when it runs out. So a wanted alarm
// holds while reads keep arriving, and a lost connection stops it within the
// on-time. Refreshes piggyback on incoming reads: no reads means no refresh,
// and the age-out OFF follows anyway.
const presenceRefreshEvery = 10 * time.Second

// presenceRetryEvery is how soon an output whose last two or more ONs failed
// is tried again; a single failure is retried on the next read, so a failed
// first ON still sounds for a tag only briefly in view. A failed refresh is
// retried with most of the on-time left, and an output that keeps failing is
// not driven at the read rate.
const presenceRetryEvery = 2 * time.Second

// presenceFailureRowEvery is how often an output that keeps failing is recorded
// again, so output_drives shows how long it was down.
const presenceFailureRowEvery = 5 * time.Minute

// driven records the result of an ON the engine sent for an output: the edge,
// a refresh or a retry. alarmID is the fire an edge ON delivers; a re-ON
// passes nil and keeps the one it has. It reports whether a re-ON is worth a
// row: its result differs from the last one saved, or it is a failure and the
// last saved one is presenceFailureRowEvery old. An output with nothing saved,
// or aged out meanwhile, is always worth one.
func (p *presence) driven(orgID, outputID int, at time.Time, ok bool, alarmID *int64) (worthRow bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	po := p.outputs[presenceKey(orgID, outputID)]
	if po == nil {
		return true // aged out meanwhile; the OFF already went
	}
	po.wanted = true
	po.attemptAt = at
	po.lastOK = ok
	po.fails++
	if ok {
		po.fails = 0
	}
	if alarmID != nil {
		po.alarmID = alarmID
	}
	if ok {
		po.delivered = true
	}
	return po.savedAt.IsZero() || po.savedOK != ok ||
		(!ok && at.Sub(po.savedAt) >= presenceFailureRowEvery)
}

// saved notes that the row for an output's ON at at was written.
func (p *presence) saved(orgID, outputID int, at time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if po := p.outputs[presenceKey(orgID, outputID)]; po != nil {
		po.savedAt, po.savedOK = at, ok
	}
}

// reOn says how a re-ON of a held output is recorded: as alarm_retry naming
// the fire while none of this output's ONs has landed, as a refresh after.
// Per output: another output of the same fire may already have delivered.
func (p *presence) reOn(orgID, outputID int) (storage.DriveCause, *int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	po := p.outputs[presenceKey(orgID, outputID)]
	if po == nil || po.delivered {
		return storage.DriveCauseRefresh, nil
	}
	return storage.DriveCauseAlarmRetry, po.alarmID
}

// refreshDue reports whether a held output's ON should be re-sent for a read at
// at: it is wanted, and its last ON is presenceRefreshEvery old if it worked,
// from an earlier read if it was the first failure in a row, and
// presenceRetryEvery old after that. A startup-grace baseline is never wanted,
// so never refreshed.
func (p *presence) refreshDue(orgID, outputID int, at time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	po := p.outputs[presenceKey(orgID, outputID)]
	if po == nil || !po.wanted {
		return false
	}
	switch {
	case po.lastOK:
		return at.Sub(po.attemptAt) >= presenceRefreshEvery
	case po.fails == 1:
		return at.After(po.attemptAt)
	default:
		return at.Sub(po.attemptAt) >= presenceRetryEvery
	}
}

func newPresence(drive driveFunc, log zerolog.Logger) *presence {
	return &presence{
		outputs: map[string]*presenceOutput{},
		drive:   drive,
		log:     log,
		afterFunc: func(d time.Duration, f func()) timerHandle {
			return time.AfterFunc(d, f)
		},
	}
}

func presenceKey(orgID, outputID int) string {
	return fmt.Sprintf("%d:%d", orgID, outputID)
}

// observe records that a member tag was seen at an output and (re)arms the
// output's age-out timer to ttl. It returns true only on the 0->1 transition
// (the caller fires ON); subsequent reads while present return false.
func (p *presence) observe(orgID int, dev outputdevice.OutputDevice, ttl time.Duration, epc string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	k := presenceKey(orgID, dev.ID)
	po := p.outputs[k]
	fresh := po == nil
	if fresh {
		po = &presenceOutput{}
		p.outputs[k] = po
	}
	po.orgID = orgID
	po.dev = dev
	po.gen++
	gen := po.gen
	if po.timer != nil {
		po.timer.Stop()
	}
	po.timer = p.afterFunc(ttl, func() { p.expire(k, gen) })
	return fresh
}

// expire drives an output off when its age-out timer fires, unless a newer read
// has rescheduled it (stale gen) or it has already been cleared. The drive
// happens outside the lock (best-effort) and is recorded with cause age_out.
func (p *presence) expire(key string, gen uint64) {
	p.mu.Lock()
	po := p.outputs[key]
	if po == nil || po.gen != gen {
		p.mu.Unlock()
		return
	}
	orgID, dev := po.orgID, po.dev
	delete(p.outputs, key)
	p.mu.Unlock()

	// drive logs and metrics a failure itself.
	p.drive(context.Background(), orgID, dev, false, 0, time.Now(), storage.DriveCauseAgeOut, nil)
}

// forget drops an output's state and stops its age-out timer without driving it
// off, so the next read is a new ON edge. It is for an ON that was never driven.
func (p *presence) forget(orgID, outputID int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := presenceKey(orgID, outputID)
	po := p.outputs[k]
	if po == nil {
		return
	}
	if po.timer != nil {
		po.timer.Stop()
	}
	delete(p.outputs, k)
}

// Close stops all outstanding timers and blocks further observes. Idempotent.
func (p *presence) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, po := range p.outputs {
		if po.timer != nil {
			po.timer.Stop()
		}
	}
	p.outputs = map[string]*presenceOutput{}
}
