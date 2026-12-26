package readerd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

type antennaRig struct {
	*rig
	faults  []readerrpc.AntennaFault
	reduced []readerrpc.PowerReduction
	err     error
	lowered int
	retried int
	polls   []map[int]int
}

func newAntennaRig(t *testing.T, autoRecover bool) *antennaRig {
	p := DefaultHealthPolicy()
	p.AutoRecover = autoRecover
	r := &antennaRig{rig: newRig(t, p, true)}
	r.m.deps.Antennas = func(context.Context) ([]readerrpc.AntennaFault, []readerrpc.PowerReduction, error) {
		return r.faults, r.reduced, r.err
	}
	r.m.deps.RecoverAntennas = func(_ context.Context, polls map[int]int) ([]readerrpc.PowerReduction, error) {
		r.polls = append(r.polls, polls)
		if polls[4] < 2 {
			r.retried++
			return r.reduced, nil
		}
		r.lowered++
		r.reduced = []readerrpc.PowerReduction{{Antenna: 4, RequestedDBm: 30, AppliedDBm: 27}}
		return r.reduced, nil
	}
	return r
}

func (r *antennaRig) tick() { r.run(H, r.m.policy.Interval) }

var trip = []readerrpc.AntennaFault{{Antenna: 4, Code: "0309"}}

func TestAntennaFault_PublishedAtOnceAndLoweredOnTheSecondPoll(t *testing.T) {
	r := newAntennaRig(t, true)
	r.faults = trip
	r.tick()
	if last := r.published[len(r.published)-1]; len(last.AntennaFaults) != 1 || r.lowered != 0 || r.retried != 1 {
		t.Fatalf("first poll: published %+v, lowered %d, retried %d; want the fault, and one try at the same power", last, r.lowered, r.retried)
	}
	r.tick()
	if last := r.published[len(r.published)-1]; r.lowered != 1 || len(last.PowerReduced) != 1 {
		t.Fatalf("second poll: lowered %d, published %+v; want one step, published", r.lowered, last)
	}
	r.faults = nil
	r.tick()
	if last := r.published[len(r.published)-1]; len(last.AntennaFaults) != 0 || len(last.PowerReduced) != 1 {
		t.Errorf("after it cleared: %+v; want no fault, the reduction still shown", last)
	}
	n := len(r.published)
	r.run(H, 5*time.Minute)
	if len(r.published) != n {
		t.Errorf("published %d more times with nothing changed", len(r.published)-n)
	}
}

func TestAntennaFault_ABriefOneKeepsItsPower(t *testing.T) {
	r := newAntennaRig(t, true)
	for range 3 {
		r.faults = trip
		r.tick()
		r.faults = nil
		r.run(H, faultMemory+r.m.policy.Interval)
	}
	if r.lowered != 0 {
		t.Errorf("lowered %d times for faults that cleared on the first try", r.lowered)
	}
}

// Every try pauses all antennas. One that runs for half a minute and trips again
// has to be lowered, not tried at the same power for ever.
func TestAntennaFault_OneThatKeepsComingBackIsLowered(t *testing.T) {
	r := newAntennaRig(t, true)
	r.faults = trip
	r.tick()
	r.faults = nil
	r.tick()
	r.faults = trip
	r.tick()
	if r.retried != 1 || r.lowered != 1 {
		t.Errorf("retried %d, lowered %d; want one try, then a step", r.retried, r.lowered)
	}
}

func TestAntennaFault_ReportOnlyWithoutAutoRecover(t *testing.T) {
	r := newAntennaRig(t, false)
	r.faults = trip
	r.run(H, 5*time.Minute)
	if r.lowered+r.retried != 0 || len(r.m.Health().AntennaFaults) != 1 {
		t.Errorf("lowered %d, health %+v; want the fault reported and nothing changed", r.lowered, r.m.Health())
	}
}

// A check that cannot run must not look like a clean one, but one lost race for
// the reader's single session is not worth reporting.
func TestAntennaCheck_FailureIsSurfaced(t *testing.T) {
	r := newAntennaRig(t, true)
	r.faults = trip
	r.tick()
	r.err = errors.New("reader busy")
	r.tick()
	if h := r.m.Health(); h.AntennaCheckError != "" || len(h.AntennaFaults) != 1 {
		t.Errorf("one failure: %+v; want the last known fault and no error yet", h)
	}
	r.tick()
	if h := r.m.Health(); h.AntennaCheckError != "reader busy" {
		t.Errorf("two failures: %+v; want the error", h)
	}
	r.err = nil
	r.tick()
	if h := r.m.Health(); h.AntennaCheckError != "" {
		t.Errorf("after a good check: %+v", h)
	}
}

func TestAntennaFault_CountedPerAntenna(t *testing.T) {
	r := newAntennaRig(t, true)
	r.faults = []readerrpc.AntennaFault{{Antenna: 1, Code: "0309"}}
	r.tick()
	r.tick()
	r.faults = append(r.faults, trip...)
	r.tick()
	if got := r.polls[len(r.polls)-1]; got[1] != 3 || got[4] != 1 {
		t.Errorf("polls = %v, want 3 for antenna 1 and 1 for the new fault", got)
	}
}

func TestAntennaFault_AFailedRecoveryKeepsTheReduction(t *testing.T) {
	r := newAntennaRig(t, true)
	r.faults = trip
	r.reduced = []readerrpc.PowerReduction{{Antenna: 4, RequestedDBm: 30, AppliedDBm: 27}}
	r.m.deps.RecoverAntennas = func(context.Context, map[int]int) ([]readerrpc.PowerReduction, error) {
		return nil, errors.New("reader busy")
	}
	r.tick()
	if h := r.m.Health(); len(h.PowerReduced) != 1 {
		t.Errorf("power_reduced = %+v, want it still reported", h.PowerReduced)
	}
}

// The setting that keeps the good antennas reading is retried on the reconcile's
// interval, since each try pauses reads, and a failure hides no fault.
func TestFaultRecovery_RetriedAndSurfaced(t *testing.T) {
	r := newAntennaRig(t, false)
	calls, fail := 0, errors.New("form refused")
	r.m.deps.FaultRecovery = func(context.Context) error { calls++; return fail }
	r.faults = trip
	r.tick()
	r.tick()
	if h := r.m.Health(); calls != 1 || len(h.AntennaFaults) != 1 || h.AntennaCheckError != "form refused" {
		t.Errorf("%d tries, %+v; want one try, its error, and the fault", calls, h)
	}
	fail = nil
	r.run(H, r.m.policy.ReconcileRetry)
	r.run(H, r.m.policy.ReconcileRetry)
	if h := r.m.Health(); calls != 2 || h.AntennaCheckError != "" {
		t.Errorf("%d tries, %+v; want a second try to clear it and no more", calls, h)
	}
}

// The reader can be reading while a reconcile keeps failing.
func TestAntennaFault_ReportedWhileTheReconcileFails(t *testing.T) {
	r := newAntennaRig(t, true)
	r.m.deps.Reconcile = func(context.Context) error { return errors.New("refused") }
	r.faults = trip
	r.tick()
	r.tick()
	if h := r.m.Health(); len(h.AntennaFaults) != 1 || r.lowered+r.retried != 0 {
		t.Errorf("%+v, changed %d times; want the fault reported and nothing written", h, r.lowered+r.retried)
	}
}

// A try that did not happen, because someone held the session, is not a try: the
// antenna still gets one at the same power before it is lowered for good.
func TestAntennaFault_ABusyReaderIsNotATry(t *testing.T) {
	r := newAntennaRig(t, true)
	recover := r.m.deps.RecoverAntennas
	r.m.deps.RecoverAntennas = func(context.Context, map[int]int) ([]readerrpc.PowerReduction, error) {
		return nil, &readerrpc.BusyError{}
	}
	r.faults = trip
	r.tick()
	r.tick()
	r.m.deps.RecoverAntennas = recover
	r.tick()
	if r.retried != 1 || r.lowered != 0 {
		t.Fatalf("retried %d, lowered %d; want one try at the same power first", r.retried, r.lowered)
	}
	r.tick()
	if r.lowered != 1 {
		t.Errorf("lowered %d, want the step after it", r.lowered)
	}
}

// Each try pauses the good antennas, so one that failed waits.
func TestAntennaFault_AFailedWriteWaits(t *testing.T) {
	r := newAntennaRig(t, true)
	tries := 0
	r.m.deps.RecoverAntennas = func(context.Context, map[int]int) ([]readerrpc.PowerReduction, error) {
		tries++
		return nil, errors.New("form refused")
	}
	r.faults = trip
	r.tick()
	r.tick()
	r.tick()
	if tries != 1 {
		t.Errorf("%d tries in three checks, want 1", tries)
	}
	r.run(H, r.m.policy.ReconcileRetry)
	if tries != 2 {
		t.Errorf("%d tries after the retry interval, want 2", tries)
	}
}

// The runbook says the daemon lowers a faulted antenna. When it cannot, the status
// has to say so: not every reader keeps the daemon's log.
func TestAntennaFault_AFailedRecoveryIsSurfaced(t *testing.T) {
	r := newAntennaRig(t, true)
	r.m.deps.RecoverAntennas = func(context.Context, map[int]int) ([]readerrpc.PowerReduction, error) {
		return nil, errors.New("not ours")
	}
	r.faults = trip
	for range 3 { // the first fails, the others wait
		r.tick()
		if h := r.m.Health(); h.AntennaCheckError != "not ours" {
			t.Fatalf("antenna_check_error = %q, want the reason", h.AntennaCheckError)
		}
	}
	r.faults = nil
	r.tick()
	if h := r.m.Health(); h.AntennaCheckError != "" {
		t.Errorf("antenna_check_error = %q after the fault cleared", h.AntennaCheckError)
	}
}
