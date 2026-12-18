// Package liveness knows which devices have gone silent. It has no link to
// MQTT, storage or metrics; the caller feeds it messages and reads events.
package liveness

import (
	"sync"
	"time"
)

// armFunc schedules an expiry check for one device after d. gen names the
// timer it was armed for; a check for an older timer is a no-op.
type armFunc func(d time.Duration, id int, gen uint64)

// Device is one tracked device.
type Device struct {
	ID        int
	OrgID     int
	Name      string
	OrgName   string
	Threshold time.Duration
}

// Event reports a change in a device's liveness. Silent is true when the device
// went silent, false when it was heard again.
type Event struct {
	Device Device
	Silent bool
}

// state is one tracked device: its deadline and its pending timer. A silent
// device has no pending timer.
type state struct {
	dev      Device
	deadline time.Time // last message (or the time added) plus the threshold
	gen      uint64
	silent   bool

	lastHeard   time.Time // zero if never heard
	silentSince time.Time // the deadline that passed; zero if not silent
}

// Tracker holds the tracked devices. One timer is pending per device at most;
// a message only moves the deadline.
//
// ponytail: one lock for all orgs. If lock wait shows in profiles, split by org.
type Tracker struct {
	mu       sync.Mutex
	now      func() time.Time
	arm      armFunc
	onChange func(Event) // always called under mu
	devices  map[int]*state
	gen      uint64
	paused   bool
}

// New returns an empty Tracker. now is the clock; arm and onChange are injected
// so tests never sleep. onChange runs under the tracker's lock, so the reports
// for one device keep their order. It must be fast and must not call the
// Tracker (it would deadlock).
func New(now func() time.Time, arm armFunc, onChange func(Event)) *Tracker {
	return &Tracker{now: now, arm: arm, onChange: onChange, devices: map[int]*state{}}
}

// Sync makes the tracked set equal to devices. A new device gets a timer from
// now. A removed device is dropped; its pending check finds no device and does
// nothing, and no event is sent. A kept device takes the new device data. If its
// threshold changed, the deadline becomes the last message (or the time added)
// plus the new threshold; a device with a pending timer gets a new timer for
// the time left, so a shorter threshold does not wait for the old timer. A
// silent device stays silent. While paused no timer is armed; Resume arms them.
func (t *Tracker) Sync(devices []Device) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	keep := make(map[int]bool, len(devices))
	for _, d := range devices {
		keep[d.ID] = true
		s, ok := t.devices[d.ID]
		if !ok {
			t.gen++
			t.devices[d.ID] = &state{dev: d, deadline: now.Add(d.Threshold), gen: t.gen}
			if !t.paused {
				t.arm(d.Threshold, d.ID, t.gen)
			}
			continue
		}
		old := s.dev.Threshold
		s.dev = d
		if d.Threshold == old {
			continue
		}
		s.deadline = s.deadline.Add(d.Threshold - old)
		if s.silent || t.paused {
			continue
		}
		t.gen++
		s.gen = t.gen
		t.arm(max(s.deadline.Sub(now), 0), d.ID, s.gen)
	}
	for id := range t.devices {
		if !keep[id] {
			delete(t.devices, id)
		}
	}
}

// Heard records a message from a device and moves its deadline. A silent
// device is heard again: it gets a new timer and onChange is called. An
// untracked device is ignored, and so is every message while paused.
func (t *Tracker) Heard(id int, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.devices[id]
	if !ok || t.paused {
		return
	}
	s.deadline = now.Add(s.dev.Threshold)
	s.lastHeard = now
	if !s.silent {
		return
	}
	s.silent = false
	s.silentSince = time.Time{}
	t.gen++
	s.gen = t.gen
	t.arm(s.dev.Threshold, id, s.gen)
	t.onChange(Event{Device: s.dev})
}

// Expire is the expiry check an armed timer runs. Before the deadline it
// re-arms for the time left; at or after it the device goes silent and
// onChange is called. A check for an old timer, an untracked device or a paused
// tracker does nothing.
func (t *Tracker) Expire(id int, gen uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.devices[id]
	if !ok || t.paused || s.gen != gen || s.silent {
		return
	}
	if now := t.now(); now.Before(s.deadline) {
		t.arm(s.deadline.Sub(now), id, gen)
		return
	}
	s.silent = true
	s.silentSince = s.deadline
	t.onChange(Event{Device: s.dev, Silent: true})
}

// Pause stops all timers, so an outage on the caller's side does not make
// devices silent. Timers have no cancel handle: a check that fires while paused
// does nothing and is not re-armed. Messages are ignored until Resume. Pause
// while paused does nothing.
func (t *Tracker) Pause() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paused = true
}

// Resume starts every device that is not silent from zero: its deadline is now
// plus its threshold, with a new timer that voids any check armed before the
// pause. A silent device stays silent. Resume while not paused does nothing.
func (t *Tracker) Resume(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.paused {
		return
	}
	t.paused = false
	for id, s := range t.devices {
		if s.silent {
			continue
		}
		s.deadline = now.Add(s.dev.Threshold)
		t.gen++
		s.gen = t.gen
		t.arm(s.dev.Threshold, id, s.gen)
	}
}

// Snapshot returns when a device was last heard (zero if never) and since when
// it has been silent (zero if not silent). Silent since is the deadline that
// passed, not the time the check ran. A message that arrives while paused is
// ignored, so it is not shown. An untracked device returns two zero times.
func (t *Tracker) Snapshot(id int) (lastHeard, silentSince time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s, ok := t.devices[id]; ok {
		return s.lastHeard, s.silentSince
	}
	return time.Time{}, time.Time{}
}
