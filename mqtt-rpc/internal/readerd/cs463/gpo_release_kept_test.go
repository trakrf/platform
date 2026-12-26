package cs463

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// heldTimers replaces the adapter's timer factory with timers that never fire
// by themselves. Calling fire[i] after a newer command is the case Stop cannot
// prevent: a callback that had already started and was waiting for the port.
type heldTimers struct {
	fire []func()
}

func (h *heldTimers) install(a *Adapter) {
	a.afterFunc = func(_ time.Duration, f func()) *time.Timer {
		h.fire = append(h.fire, f)
		return time.NewTimer(time.Hour)
	}
}

// A retry left over from a failed release writes nothing once a newer command
// has succeeded, so it cannot cut a newer ON short.
func TestGpoSet_NewerCommandSupersedesAReleaseRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		on   bool
	}{{"ON", true}, {"OFF", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeOps{gpoOffErr: errVendorTimeout}
			a := NewAdapter(f, AdapterConfig{AntennaCount: 4})
			h := &heldTimers{}
			h.install(a)

			if err := a.GpoSet(context.Background(), 2, true, 5000); err != nil {
				t.Fatalf("first ON: %v", err)
			}
			h.fire[0]() // the release fails and arms a retry
			if len(h.fire) != 2 {
				t.Fatalf("%d timers after the failed release, want 2", len(h.fire))
			}
			f.setGPOErrs(nil, nil)
			if err := a.GpoSet(context.Background(), 2, tc.on, 5000); err != nil {
				t.Fatalf("newer command: %v", err)
			}
			h.fire[1]()

			want := []gpoCall{{2, true}, {2, false}, {2, tc.on}}
			wantGPOCalls(t, f, want...)
			if !tc.on {
				return
			}
			h.fire[2]() // the newer ON's own release still works
			wantGPOCalls(t, f, append(want, gpoCall{2, false})...)
		})
	}
}

// A sweep that could not drive a port off leaves that port's release running:
// it is all that will turn the output off.
func TestOutputsOff_FailedSweepKeepsTheRunningRelease(t *testing.T) {
	f := &fakeOps{}
	l := &fakeLines{f: f}
	a := newSafeAdapter(f, l, nil)
	h := &heldTimers{}
	h.install(a)

	if err := a.GpoSet(context.Background(), 3, true, 5000); err != nil {
		t.Fatalf("ON: %v", err)
	}
	f.setGPOErrs(nil, errVendorTimeout)
	l.setErr = errVendorTimeout
	if err := a.OutputsOff(context.Background(), false); err == nil {
		t.Fatal("OutputsOff = nil, want an error")
	}
	f.setGPOErrs(nil, nil)
	l.setErr = nil
	before := len(f.ioSnapshot())
	h.fire[0]()

	want := []string{"sysfs:3:false", "api:3:false", "sysfs:3:false"}
	if got := f.ioSnapshot()[before:]; !reflect.DeepEqual(got, want) {
		t.Errorf("release after a failed sweep wrote %v, want %v", got, want)
	}
}

// An ON that timed out can still be applied once the vendor app recovers, after
// our sysfs OFF. So the release repeats until /API accepts an OFF, whether the
// output went off by its release or by an explicit OFF.
func TestGpoSet_FailedOnKeepsReleasingUntilTheAPIAcceptsAnOff(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
	}{{"release", false}, {"explicit OFF", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeOps{gpoOnErr: errVendorTimeout, gpoOffErr: errVendorTimeout}
			l := &fakeLines{f: f}
			a := newSafeAdapter(f, l, nil)
			h := &heldTimers{}
			h.install(a)

			if err := a.GpoSet(context.Background(), 2, true, 5000); err == nil {
				t.Fatal("ON = nil, want the vendor error")
			}
			if tc.explicit {
				if err := a.GpoSet(context.Background(), 2, false, 0); err != nil {
					t.Fatalf("OFF = %v, want nil (sysfs drove it off)", err)
				}
			} else {
				h.fire[0]()
			}
			if len(h.fire) != 2 {
				t.Fatalf("%d timers after a sysfs-only OFF, want 2", len(h.fire))
			}

			// The vendor app recovers and applies the abandoned ON.
			if err := l.Set(2, true); err != nil {
				t.Fatal(err)
			}
			f.setGPOErrs(nil, nil)
			h.fire[1]()
			if l.value[2] {
				t.Error("port 2 still on after the late ON")
			}
			if len(h.fire) != 2 {
				t.Errorf("%d timers after /API accepted the OFF, want no more than 2", len(h.fire))
			}
		})
	}
}

// A restarted daemon cannot know whether the process before it left an ON
// queued in a hung vendor app. So a start sweep that /API did not accept keeps
// repeating the OFF, on every port, until it does.
func TestOutputsOff_StartSweepRepeatsUntilTheAPIAcceptsAnOff(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sysfsErr error
	}{{"sysfs worked", nil}, {"every path failed", errVendorTimeout}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeOps{gpoOffErr: errVendorTimeout}
			l := &fakeLines{f: f, setErr: tc.sysfsErr}
			a := newSafeAdapter(f, l, nil)
			h := &heldTimers{}
			h.install(a)

			if err := a.OutputsOff(context.Background(), false); (err != nil) != (tc.sysfsErr != nil) {
				t.Fatalf("OutputsOff = %v", err)
			}
			if len(h.fire) != gpoPortCount {
				t.Fatalf("%d timers after the start sweep, want one per port", len(h.fire))
			}

			// The vendor app recovers and applies the old process's ON.
			l.setErr = nil
			if err := l.Set(2, true); err != nil {
				t.Fatal(err)
			}
			f.setGPOErrs(nil, nil)
			for _, fire := range h.fire[:gpoPortCount] {
				fire()
			}
			if l.value[2] {
				t.Error("port 2 still on after the late ON")
			}
			if len(h.fire) != gpoPortCount {
				t.Errorf("%d timers after /API accepted the OFFs, want no more than %d", len(h.fire), gpoPortCount)
			}
		})
	}
}

// A release that has to repeat must not log like one that is finished.
func TestGpoSet_ReleaseLogSaysWhenARetryIsArmed(t *testing.T) {
	var buf syncBuffer
	log := zerolog.New(&buf)
	f := &fakeOps{gpoOnErr: errVendorTimeout, gpoOffErr: errVendorTimeout}
	a := newSafeAdapter(f, &fakeLines{f: f}, &log)
	h := &heldTimers{}
	h.install(a)

	if err := a.GpoSet(context.Background(), 2, true, 5000); err == nil {
		t.Fatal("ON = nil, want the vendor error")
	}
	const repeating, done = `"message":"gpo auto-off repeating`, `"message":"gpo auto-off"`
	h.fire[0]()
	if out := buf.String(); !strings.Contains(out, repeating) || strings.Contains(out, done) {
		t.Errorf("a release with a retry armed logged:\n%s", out)
	}
	f.setGPOErrs(nil, nil)
	h.fire[1]()
	if out := buf.String(); !strings.Contains(out, done) {
		t.Errorf("the finished release was not logged:\n%s", out)
	}
}
