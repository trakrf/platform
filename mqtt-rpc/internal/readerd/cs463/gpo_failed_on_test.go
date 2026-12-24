package cs463

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

func (f *fakeOps) setGPOErrs(on, off error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gpoOnErr, f.gpoOffErr = on, off
}

func wantGPOCalls(t *testing.T, f *fakeOps, want ...gpoCall) {
	t.Helper()
	if got := f.gpoSnapshot(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v", got, want)
	}
}

var errVendorTimeout = errors.New("vendor app timed out")

// The cloud refreshes a wanted alarm by repeating the ON. A repeat that fails
// must not take the running release with it: the output is still on from the
// first ON, and that release is all that will turn it off.
func TestGpoSet_FailedRepeatOnKeepsTheRunningRelease(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 2, true, 100); err != nil {
		t.Fatalf("first ON: %v", err)
	}
	f.setGPOErrs(errVendorTimeout, nil)
	// Its own on-time is far longer, so only the first ON's release can be the
	// OFF seen below.
	if err := a.GpoSet(context.Background(), 2, true, 60_000); err == nil {
		t.Fatal("repeat ON = nil, want the vendor error")
	}
	time.Sleep(250 * time.Millisecond)

	wantGPOCalls(t, f, gpoCall{2, true}, gpoCall{2, true}, gpoCall{2, false})
}

// The release comes due while the failing repeat is still waiting on the vendor
// app. It waits its turn on the port, then still turns the output off.
func TestGpoSet_ReleaseDueDuringAFailingOnStillFires(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 2, true, 40); err != nil {
		t.Fatalf("first ON: %v", err)
	}
	f.gpoOnDelay = 120 * time.Millisecond
	f.setGPOErrs(errVendorTimeout, nil)
	if err := a.GpoSet(context.Background(), 2, true, 60_000); err == nil {
		t.Fatal("repeat ON = nil, want the vendor error")
	}
	time.Sleep(100 * time.Millisecond)

	wantGPOCalls(t, f, gpoCall{2, true}, gpoCall{2, true}, gpoCall{2, false})
}

// The same overlap with a repeat that succeeds: the old release must not cut
// the newer ON short.
func TestGpoSet_ReleaseDueDuringASucceedingOnIsSuperseded(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 2, true, 40); err != nil {
		t.Fatalf("first ON: %v", err)
	}
	f.gpoOnDelay = 120 * time.Millisecond
	if err := a.GpoSet(context.Background(), 2, true, 60_000); err != nil {
		t.Fatalf("repeat ON: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	wantGPOCalls(t, f, gpoCall{2, true}, gpoCall{2, true})
}

// A first ON that times out may still have moved the pin, so it surfaces its
// error and leaves a release running.
func TestGpoSet_FailedFirstOnStillReleases(t *testing.T) {
	f := &fakeOps{gpoOnErr: errVendorTimeout}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 1, true, 40); !errors.Is(err, errVendorTimeout) {
		t.Fatalf("GpoSet = %v, want the vendor error", err)
	}
	time.Sleep(150 * time.Millisecond)

	wantGPOCalls(t, f, gpoCall{1, true}, gpoCall{1, false})
}

// An explicit OFF that fails on every path leaves the output on, so it must
// leave the release running too.
func TestGpoSet_FailedOffKeepsTheRunningRelease(t *testing.T) {
	f := &fakeOps{gpoOffErr: errVendorTimeout}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})

	if err := a.GpoSet(context.Background(), 3, true, 100); err != nil {
		t.Fatalf("ON: %v", err)
	}
	if err := a.GpoSet(context.Background(), 3, false, 0); err == nil {
		t.Fatal("OFF = nil, want the vendor error")
	}
	f.setGPOErrs(nil, nil)
	time.Sleep(250 * time.Millisecond)

	wantGPOCalls(t, f, gpoCall{3, true}, gpoCall{3, false}, gpoCall{3, false})
}

// A release that fails retries until an OFF lands, then stops.
func TestGpoSet_FailedReleaseRetriesUntilItLands(t *testing.T) {
	var buf syncBuffer
	log := zerolog.New(&buf)
	f := &fakeOps{gpoOffErr: errVendorTimeout}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4, Logger: &log})
	spy := &timerSpy{}
	spy.install(a) // every timer fires after 10 ms

	if err := a.GpoSet(context.Background(), 2, true, 5000); err != nil {
		t.Fatalf("ON: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	f.setGPOErrs(nil, nil)
	time.Sleep(100 * time.Millisecond)

	asks := spy.requested()
	if len(asks) < 3 || asks[0] != 5*time.Second || asks[1] != gpoReleaseRetry || asks[2] != gpoReleaseRetry {
		t.Fatalf("timers = %v, want the 5s on-time and then %v retries", asks, gpoReleaseRetry)
	}
	if got := f.gpoSnapshot(); len(got) != len(asks)+1 {
		t.Errorf("%d calls for %d timers, want one OFF per timer after the ON", len(got), len(asks))
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(spy.requested()); n != len(asks) {
		t.Errorf("still arming timers after the OFF landed: %d, then %d", len(asks), n)
	}
	if !strings.Contains(buf.String(), "gpo auto-off failed") {
		t.Errorf("a failed release was not logged:\n%s", buf.String())
	}
}

// The reader has four ports. A command for any other drives nothing and leaves
// no release behind to retry for ever.
func TestGpoSet_PortOutOfRangeArmsNothing(t *testing.T) {
	f := &fakeOps{}
	a := NewAdapter(f, AdapterConfig{AntennaCount: 4})
	spy := &timerSpy{}
	spy.install(a)

	for _, port := range []int{0, 5} {
		if err := a.GpoSet(context.Background(), port, true, 40); err == nil {
			t.Errorf("port %d: want an out-of-range error", port)
		}
	}
	if got := spy.requested(); len(got) != 0 {
		t.Errorf("timers = %v, want none", got)
	}
	wantGPOCalls(t, f)
}
