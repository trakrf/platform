package liveness

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type armed struct {
	d   time.Duration
	id  int
	gen uint64
}

type harness struct {
	tr     *Tracker
	now    time.Time
	arms   []armed
	events []Event

	unlockedOnChange bool
}

var gw1 = Device{ID: 1, OrgID: 7, Name: "gw-1", OrgName: "Acme", Threshold: 10 * time.Second}

// fire runs the armed check a after the clock moves to the time it was due.
func (h *harness) fire(a armed, at time.Duration) {
	h.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(at)
	h.tr.Expire(a.id, a.gen)
}

func newHarness() *harness {
	h := &harness{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	h.tr = New(
		func() time.Time { return h.now },
		func(d time.Duration, id int, gen uint64) { h.arms = append(h.arms, armed{d, id, gen}) },
		func(e Event) {
			// onChange must run under the lock: a held lock fails TryLock.
			if h.tr.mu.TryLock() {
				h.tr.mu.Unlock()
				h.unlockedOnChange = true
			}
			h.events = append(h.events, e)
		},
	)
	return h
}

func TestTracker_MessagesInsideTheThresholdGiveNoEvent(t *testing.T) {
	h := newHarness()
	start := h.now
	at := func(d time.Duration) time.Time { return start.Add(d) }
	h.tr.Sync([]Device{gw1})

	// No gap between messages is longer than 8s. Each check finds a moved
	// deadline and re-arms for the time left.
	h.now = at(4 * time.Second)
	h.tr.Heard(1, h.now)
	h.now = at(8 * time.Second)
	h.tr.Heard(1, h.now) // deadline 18s
	h.fire(h.arms[0], 10*time.Second)
	h.now = at(16 * time.Second)
	h.tr.Heard(1, h.now) // deadline 26s
	h.fire(h.arms[1], 18*time.Second)
	h.now = at(24 * time.Second)
	h.tr.Heard(1, h.now) // deadline 34s
	h.fire(h.arms[2], 26*time.Second)

	assert.Empty(t, h.events)
	assert.Equal(t, []armed{
		{10 * time.Second, 1, 1},
		{8 * time.Second, 1, 1},
		{8 * time.Second, 1, 1},
		{8 * time.Second, 1, 1},
	}, h.arms, "one timer, re-armed for the time left; a message only moves the deadline")
}

func TestTracker_NoMessageForOneThresholdGoesSilentOnce(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.now = h.now.Add(4 * time.Second)
	h.tr.Heard(1, h.now) // deadline moves to 14s

	h.fire(h.arms[0], 10*time.Second)
	assert.Empty(t, h.events, "the deadline moved; the check re-arms")
	assert.Equal(t, armed{4 * time.Second, 1, 1}, h.arms[1], "re-armed for the time left, same timer")

	h.fire(h.arms[1], 14*time.Second)
	assert.Equal(t, []Event{{Device: gw1, Silent: true}}, h.events)
	assert.Len(t, h.arms, 2, "a silent device has no pending timer")
	assert.False(t, h.unlockedOnChange)
}

func TestTracker_SilentDeviceHeardGivesOneHeardAgain(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.fire(h.arms[0], 10*time.Second)

	h.now = h.now.Add(5 * time.Second)
	h.tr.Heard(1, h.now)
	h.tr.Heard(1, h.now) // a second message is not a second recovery

	assert.Equal(t, []Event{{Device: gw1, Silent: true}, {Device: gw1, Silent: false}}, h.events)
	assert.Equal(t, armed{10 * time.Second, 1, 2}, h.arms[1], "heard again arms a new timer")
	assert.Len(t, h.arms, 2)
	assert.False(t, h.unlockedOnChange)

	h.fire(h.arms[1], 25*time.Second)
	assert.Equal(t, Event{Device: gw1, Silent: true}, h.events[2], "it can go silent again")
}

func TestTracker_DeviceNeverHeardGoesSilent(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})

	h.fire(h.arms[0], 9*time.Second) // early check: not yet
	assert.Empty(t, h.events)
	h.fire(h.arms[1], 10*time.Second)
	assert.Equal(t, []Event{{Device: gw1, Silent: true}}, h.events)
}

func TestTracker_OldTimerFiringLateDoesNothing(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	stale := h.arms[0]
	h.fire(stale, 10*time.Second) // silent
	h.tr.Heard(1, h.now)          // heard again: a new timer, gen 2

	h.fire(stale, 30*time.Second) // past the new deadline, but the old timer
	assert.Len(t, h.events, 2, "silent and heard again only")
	assert.Len(t, h.arms, 2, "the old timer arms nothing")

	h.tr.Expire(999, 1) // an untracked device
	assert.Len(t, h.events, 2)
}

func TestTracker_SyncRemovesDeviceAndItsTimerDoesNotFire(t *testing.T) {
	h := newHarness()
	gw2 := Device{ID: 2, OrgID: 7, Name: "gw-2", OrgName: "Acme", Threshold: 10 * time.Second}
	h.tr.Sync([]Device{gw1, gw2})
	removed := h.arms[0]

	h.tr.Sync([]Device{gw2})
	h.fire(removed, 10*time.Second)
	assert.Empty(t, h.events, "a removed device never goes silent")

	h.tr.Heard(1, h.now) // ignored: no tracking, no timer
	assert.Len(t, h.arms, 2)

	h.tr.Sync([]Device{gw1, gw2}) // added again: a fresh timer; the old one stays dead
	h.fire(removed, 20*time.Second)
	assert.Empty(t, h.events)
	assert.Len(t, h.arms, 3)
}

func TestTracker_SyncChangesThresholdAndItApplies(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.now = h.now.Add(4 * time.Second)
	h.tr.Heard(1, h.now) // last message at 4s

	// Shorter: deadline is 4s + 5s = 9s, so it must not wait for the old timer.
	short := gw1
	short.Threshold = 5 * time.Second
	h.now = h.now.Add(2 * time.Second) // 6s
	h.tr.Sync([]Device{short})
	assert.Equal(t, armed{3 * time.Second, 1, 2}, h.arms[1], "re-armed for the time left, new timer")
	h.fire(h.arms[0], 10*time.Second)
	assert.Empty(t, h.events, "the old timer is a no-op")
	h.fire(h.arms[1], 9*time.Second)
	assert.Equal(t, []Event{{Device: short, Silent: true}}, h.events)

	// A silent device stays silent when its threshold changes.
	long := gw1
	long.Threshold = 30 * time.Second
	h.tr.Sync([]Device{long})
	assert.Len(t, h.events, 1)
	assert.Len(t, h.arms, 2)

	// Heard again uses the new threshold and the new device data.
	h.tr.Heard(1, h.now)
	assert.Equal(t, Event{Device: long}, h.events[1])
	assert.Equal(t, armed{30 * time.Second, 1, 3}, h.arms[2])

	// Longer: the deadline moves to the last message (9s) plus 60s, and Sync arms
	// a new timer for the time left. The old timers are no-ops.
	longer := long
	longer.Threshold = 60 * time.Second
	longer.Name = "renamed"
	h.tr.Sync([]Device{longer})
	require.Len(t, h.arms, 4)
	assert.Equal(t, armed{60 * time.Second, 1, 4}, h.arms[3], "Sync arms a new timer for the new threshold")
	assert.Equal(t, "renamed", h.tr.devices[1].dev.Name, "stored data follows the list")

	h.fire(h.arms[2], 39*time.Second) // old timer, past the old deadline
	assert.Len(t, h.events, 2)
	assert.Len(t, h.arms, 4)
	h.fire(h.arms[3], 39*time.Second) // the old deadline passes: not silent yet
	assert.Len(t, h.events, 2, "the longer threshold holds past the old deadline")
	require.Len(t, h.arms, 5)
	assert.Equal(t, armed{30 * time.Second, 1, 4}, h.arms[4], "re-armed for the time left")

	h.fire(h.arms[4], 69*time.Second) // new deadline: 9s + 60s
	assert.Equal(t, Event{Device: longer, Silent: true}, h.events[2])
}

func TestTracker_PauseThenLongWaitThenResumeGivesNoEventForOneThreshold(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	old := h.arms[0]

	h.tr.Pause()
	h.fire(old, 10*time.Second) // the check fires while paused
	assert.Empty(t, h.events, "no event while paused")
	assert.Len(t, h.arms, 1, "no re-arm while paused")

	h.now = h.now.Add(time.Hour)
	h.tr.Resume(h.now)
	assert.Equal(t, armed{10 * time.Second, 1, 2}, h.arms[1], "one full threshold from resume, new timer")
	h.fire(old, 3630*time.Second) // old timer from before the pause
	assert.Empty(t, h.events, "the old timer is a no-op")

	h.fire(h.arms[1], 3619*time.Second) // early: not yet
	assert.Empty(t, h.events)
	h.fire(h.arms[2], 3620*time.Second)
	assert.Equal(t, []Event{{Device: gw1, Silent: true}}, h.events)
}

func TestTracker_SilentBeforePauseStaysSilent(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.fire(h.arms[0], 10*time.Second)

	h.tr.Pause()
	h.tr.Resume(h.now.Add(time.Minute))

	assert.Equal(t, []Event{{Device: gw1, Silent: true}}, h.events, "no heard-again event")
	assert.Len(t, h.arms, 1, "a silent device gets no timer on resume")
	h.tr.Heard(1, h.now)
	assert.Len(t, h.events, 2, "it can still be heard again")
}

func TestTracker_SyncWhilePaused(t *testing.T) {
	h := newHarness()
	gw2 := Device{ID: 2, OrgID: 7, Name: "gw-2", OrgName: "Acme", Threshold: 10 * time.Second}
	h.tr.Sync([]Device{gw1})
	h.tr.Pause()

	h.tr.Sync([]Device{gw2}) // gw1 removed, gw2 new
	assert.Len(t, h.arms, 1, "a new device gets no timer while paused")
	assert.NotContains(t, h.tr.devices, 1)

	h.tr.Resume(h.now)
	assert.Equal(t, armed{10 * time.Second, 2, 3}, h.arms[1], "the new device starts on resume")
	assert.Len(t, h.arms, 2)
}

func TestTracker_SyncChangedThresholdWhilePausedArmsOnResume(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.tr.Pause()

	long := gw1
	long.Threshold = 30 * time.Second
	h.tr.Sync([]Device{long})
	assert.Len(t, h.arms, 1, "a changed threshold arms no timer while paused")

	h.tr.Resume(h.now)
	require.Len(t, h.arms, 2)
	assert.Equal(t, 30*time.Second, h.arms[1].d, "one full new threshold from resume")
}

func TestTracker_SyncThresholdShortenedPastDeadlineArmsZeroAndGoesSilent(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.now = h.now.Add(8 * time.Second)

	short := gw1
	short.Threshold = 5 * time.Second // new deadline 5s is already past at 8s
	h.tr.Sync([]Device{short})
	require.Len(t, h.arms, 2)
	assert.Equal(t, armed{0, 1, 2}, h.arms[1], "armed for zero, not a negative time")

	h.fire(h.arms[1], 8*time.Second)
	assert.Equal(t, []Event{{Device: short, Silent: true}}, h.events)
}

func TestTracker_HeardWhilePausedIsIgnored(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.fire(h.arms[0], 10*time.Second) // silent
	h.tr.Pause()

	h.tr.Heard(1, h.now)
	assert.Len(t, h.events, 1, "no heard-again while paused")
	assert.Len(t, h.arms, 1, "no timer while paused")
	assert.True(t, h.tr.devices[1].silent)
}

func TestTracker_RepeatedPauseAndResumeKeepOneTimer(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})

	h.tr.Resume(h.now) // without Pause: nothing
	assert.Len(t, h.arms, 1)

	h.tr.Pause()
	h.tr.Pause()
	h.tr.Resume(h.now)
	h.tr.Resume(h.now)
	assert.Len(t, h.arms, 2, "one new timer in all")

	h.fire(h.arms[0], 10*time.Second) // the pre-pause timer
	h.fire(h.arms[1], 10*time.Second)
	assert.Equal(t, []Event{{Device: gw1, Silent: true}}, h.events)
}

func TestTracker_SnapshotOfHeardDeviceHasLastHeardAndNoSilentSince(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.now = h.now.Add(4 * time.Second)
	h.tr.Heard(1, h.now)

	lastHeard, silentSince := h.tr.Snapshot(1)
	assert.Equal(t, h.now, lastHeard)
	assert.True(t, silentSince.IsZero())
}

func TestTracker_SnapshotOfSilentDeviceHasSilentSince(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.now = h.now.Add(4 * time.Second)
	heardAt := h.now
	h.tr.Heard(1, heardAt)
	h.fire(h.arms[0], 20*time.Second) // the check runs 6s after the deadline at 14s

	lastHeard, silentSince := h.tr.Snapshot(1)
	assert.Equal(t, heardAt, lastHeard)
	assert.Equal(t, heardAt.Add(gw1.Threshold), silentSince, "the deadline that passed")

	h.now = h.now.Add(20 * time.Second)
	h.tr.Heard(1, h.now)
	_, silentSince = h.tr.Snapshot(1)
	assert.True(t, silentSince.IsZero(), "heard again clears it")
}

func TestTracker_SnapshotOfNeverHeardDeviceHasZeroLastHeard(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})

	lastHeard, silentSince := h.tr.Snapshot(1)
	assert.True(t, lastHeard.IsZero())
	assert.True(t, silentSince.IsZero())

	start := h.now
	h.fire(h.arms[0], 17*time.Second) // silent without ever being heard; the check runs late
	lastHeard, silentSince = h.tr.Snapshot(1)
	assert.True(t, lastHeard.IsZero())
	assert.Equal(t, start.Add(gw1.Threshold), silentSince, "the deadline, not the time of the check")

	lastHeard, silentSince = h.tr.Snapshot(999) // untracked
	assert.True(t, lastHeard.IsZero())
	assert.True(t, silentSince.IsZero())
}

func TestTracker_SnapshotIgnoresMessageDuringPause(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	h.tr.Pause()
	h.now = h.now.Add(time.Second)
	h.tr.Heard(1, h.now)

	lastHeard, _ := h.tr.Snapshot(1)
	assert.True(t, lastHeard.IsZero(), "a message during a pause is not recorded")
}

func TestTracker_HeardDuringWentSilentReportIsReportedAfterIt(t *testing.T) {
	h := newHarness()
	h.tr.Sync([]Device{gw1})
	inner := h.tr.onChange
	h.tr.onChange = func(e Event) {
		if e.Silent && h.tr.mu.TryLock() {
			// The tracker is open while the went-silent report is in flight: a
			// message gets in now and is reported before it.
			h.tr.mu.Unlock()
			h.tr.Heard(1, h.now)
		}
		inner(e)
	}

	h.fire(h.arms[0], 10*time.Second)
	h.tr.Heard(1, h.now) // the message arrives after the report

	require.Len(t, h.events, 2)
	assert.Equal(t, []Event{{Device: gw1, Silent: true}, {Device: gw1}}, h.events, "went silent, then heard again")
	_, silentSince := h.tr.Snapshot(1)
	assert.Equal(t, h.events[1].Silent, !silentSince.IsZero(), "the last report matches the state")
}

func TestTracker_ConcurrentCallsKeepLastReportEqualToState(t *testing.T) {
	devs := []Device{
		{ID: 1, Threshold: time.Second},
		{ID: 2, Threshold: time.Second},
		{ID: 3, Threshold: time.Second}, // added and removed again and again
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var tick atomic.Int64
	clock := func() time.Time { return start.Add(time.Duration(tick.Add(1)) * time.Second) }

	var gm sync.Mutex
	gens := map[int]uint64{}
	last := map[int]bool{} // written only by onChange, which runs under the tracker's lock
	reports := 0
	tr := New(clock,
		func(_ time.Duration, id int, gen uint64) {
			gm.Lock()
			gens[id] = gen
			gm.Unlock()
		},
		func(e Event) {
			last[e.Device.ID] = e.Silent
			reports++
		},
	)
	tr.Sync(devs)

	// One deterministic silent + heard-again pair, so reports > 0 does not
	// depend on how the goroutines below are scheduled.
	gm.Lock()
	g := gens[1]
	gm.Unlock()
	tick.Add(10) // past device 1's deadline
	tr.Expire(1, g)
	tr.Heard(1, clock())
	require.Equal(t, 2, reports)

	const n = 2000
	var wg sync.WaitGroup
	run := func(f func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range n {
				f(i)
			}
		}()
	}
	run(func(i int) { tr.Heard(1+i%3, clock()) })
	run(func(i int) {
		gm.Lock()
		gen := gens[1+i%3]
		gm.Unlock()
		tr.Expire(1+i%3, gen)
	})
	run(func(i int) { tr.Sync(devs[:2+i%2]) })
	run(func(i int) {
		if i%2 == 0 {
			tr.Pause()
		} else {
			tr.Resume(clock())
		}
	})
	run(func(i int) { tr.Snapshot(1 + i%3) })
	wg.Wait()

	// Device 3 is skipped: a removed device sends no report, so a consumer must
	// drop its last report on removal.
	for _, id := range []int{1, 2} {
		_, silentSince := tr.Snapshot(id)
		assert.Equal(t, !silentSince.IsZero(), last[id], "device %d", id)
	}
}
