package ingest

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/services/topicroute"
	"github.com/trakrf/platform/backend/internal/storage"
)

type firstCall struct {
	org, dev int
	at       time.Time
}

// firstStore records first-heartbeat saves. A save announces itself on
// entered, waits on hold when set, fails with err when set, and otherwise sets
// the route's first heartbeat in lister, as the database would.
type firstStore struct {
	*arrivalStore
	lister  *syncLister
	entered chan struct{}

	mu    sync.Mutex
	calls []firstCall
	err   error
	hold  chan struct{}
}

func (f *firstStore) MarkFirstHeartbeat(_ context.Context, orgID, deviceID int, at time.Time) error {
	f.mu.Lock()
	f.calls = append(f.calls, firstCall{orgID, deviceID, at})
	err, hold := f.err, f.hold
	f.mu.Unlock()
	f.entered <- struct{}{}
	if hold != nil {
		<-hold
	}
	if err != nil {
		return err
	}
	m := maps.Clone(f.lister.m)
	for topic, r := range m {
		if r.ScanDeviceID == deviceID && r.FirstHeartbeatAt == nil {
			r.FirstHeartbeatAt = &at
			m[topic] = r
		}
	}
	f.lister.m = m
	return nil
}

func (f *firstStore) saves() []firstCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]firstCall(nil), f.calls...)
}

// lockedBuffer is a log sink safe for the actors' and the save's concurrent writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// firstRig is a subscriber on a real registry, wired by TrackLiveness and
// resumed. The lister signals synced on each reconcile. In org 1: "cs" is a
// reader with a first heartbeat (20), "cs-new" one without (21), "cs-off" an inactive one without (22).
type firstRig struct {
	s      *Subscriber
	store  *firstStore
	tr     *liveness.Tracker
	synced chan struct{}
	logs   *lockedBuffer
}

func newFirstRig(t *testing.T, withTracker bool) *firstRig {
	t.Helper()
	first := time.Now().Add(-time.Hour)
	lister := &syncLister{m: map[string]storage.ScanRoute{
		"cs":     {OrgID: 1, ScanDeviceID: 20, DeviceType: scandevice.DeviceTypeCS463, IsActive: true, FirstHeartbeatAt: &first},
		"cs-new": {OrgID: 1, ScanDeviceID: 21, DeviceType: scandevice.DeviceTypeCS463, IsActive: true},
		"cs-off": {OrgID: 1, ScanDeviceID: 22, DeviceType: scandevice.DeviceTypeCS463},
	}}
	g := &firstRig{synced: make(chan struct{}, 8), logs: &lockedBuffer{}}
	log := zerolog.New(g.logs)
	reg := topicroute.NewRegistry(lister, log)
	require.NoError(t, reg.Reconcile(context.Background()))
	g.store = &firstStore{arrivalStore: &arrivalStore{actorStore: newActorStore()}, lister: lister, entered: make(chan struct{}, 8)}
	g.s = &Subscriber{cfg: syncCfg, store: g.store, registry: reg, log: log}
	if withTracker {
		g.tr = g.s.TrackLiveness(log)
		g.tr.Resume(time.Now())
	}
	lister.listed = g.synced
	t.Cleanup(func() {
		g.s.Stop()
		lister.m = nil // the gauge is global: remove every series
		_ = reg.Reconcile(context.Background())
		reg.SetOnReconcile(nil)
	})
	return g
}

// recv waits for a signal, and fails the test instead of hanging.
func recv(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatal("no signal")
	}
}

func (g *firstRig) send(t *testing.T, topic, fixture string) {
	t.Helper()
	g.s.handleMessage(nil, topicMessage{topic: topic, payload: loadFixture(t, fixture)})
}

// saving is the number of first-heartbeat saves in flight. It is set on the
// callback, so 0 right after handleMessage means no save was started.
func (g *firstRig) saving() int {
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	return len(g.s.marking)
}

// tracked reports whether the tracker knows the device: Heard stores a time
// only for a tracked device.
func (g *firstRig) tracked(id int) bool {
	g.tr.Heard(id, time.Now())
	heard, _ := g.tr.Snapshot(id)
	return !heard.IsZero()
}

func TestFirstHeartbeat_SavesArrivalTimeAndStartsTracking(t *testing.T) {
	g := newFirstRig(t, true)
	require.False(t, g.tracked(21))

	g.send(t, "cs-new", "cs463_heartbeat.json")
	recv(t, g.synced)
	require.Eventually(t, func() bool { return g.tracked(21) }, time.Second, time.Millisecond, "tracked after the reconcile, not at the next periodic one")

	saves := g.store.saves()
	require.Len(t, saves, 1)
	assert.Equal(t, 1, saves[0].org)
	assert.Equal(t, 21, saves[0].dev)
	require.Eventually(t, func() bool { return len(g.store.arrivals()) == 1 }, time.Second, time.Millisecond)
	assert.True(t, saves[0].at.Equal(g.store.arrivals()[0]), "the arrival time, as the ingest sees it")
	assert.Eventually(t, func() bool { return g.saving() == 0 }, time.Second, time.Millisecond)
}

func TestFirstHeartbeat_CallbackDoesNotWaitForTheSave(t *testing.T) {
	g := newFirstRig(t, true)
	hold := make(chan struct{})
	g.store.hold = hold

	returned := make(chan struct{})
	go func() {
		g.send(t, "cs-new", "cs463_heartbeat.json")
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("handleMessage waited on the database")
	}
	recv(t, g.store.entered) // the save is running, and still held
	assert.Equal(t, 1, g.saving())

	close(hold)
	recv(t, g.synced)
	require.Eventually(t, func() bool { return g.tracked(21) }, time.Second, time.Millisecond)
}

func TestFirstHeartbeat_SecondHeartbeatWhileSavingStartsNoSecondSave(t *testing.T) {
	g := newFirstRig(t, true)
	hold := make(chan struct{})
	g.store.hold = hold

	g.send(t, "cs-new", "cs463_heartbeat.json")
	recv(t, g.store.entered)
	g.send(t, "cs-new", "cs463_heartbeat.json")
	close(hold)
	recv(t, g.synced)

	assert.Len(t, g.store.saves(), 1, "the second heartbeat is dropped, not queued")
}

func TestFirstHeartbeat_FailedSaveIsLoggedAndTheNextHeartbeatRetries(t *testing.T) {
	g := newFirstRig(t, true)
	g.store.err = errors.New("db down")

	g.send(t, "cs-new", "cs463_heartbeat.json")
	recv(t, g.store.entered)
	require.Eventually(t, func() bool { return g.saving() == 0 }, time.Second, time.Millisecond)

	assert.Contains(t, g.logs.String(), "first heartbeat save failed")
	assert.Contains(t, g.logs.String(), "db down")
	assert.False(t, g.tracked(21))
	assert.Empty(t, g.synced, "no reconcile after a failed save")

	g.store.mu.Lock()
	g.store.err = nil
	g.store.mu.Unlock()
	g.send(t, "cs-new", "cs463_heartbeat.json")
	recv(t, g.synced)

	assert.Len(t, g.store.saves(), 2)
	require.Eventually(t, func() bool { return g.tracked(21) }, time.Second, time.Millisecond)
}

func TestFirstHeartbeat_AfterStopStartsNoSave(t *testing.T) {
	g := newFirstRig(t, true)
	g.s.Stop()

	g.send(t, "cs-new", "cs463_heartbeat.json")

	assert.Zero(t, g.saving())
	assert.Empty(t, g.store.saves())
}

func TestFirstHeartbeat_ReadSavesNothing(t *testing.T) {
	g := newFirstRig(t, true)

	g.send(t, "cs-new", "cs463_read.json")

	assert.Zero(t, g.saving())
	assert.Empty(t, g.store.saves())
	waitAudited(t, g.store.arrivalStore, 1)
}

func TestFirstHeartbeat_ReaderWithAFirstHeartbeatSavesNothing(t *testing.T) {
	g := newFirstRig(t, true)

	g.send(t, "cs", "cs463_heartbeat.json")

	assert.Zero(t, g.saving())
	assert.Empty(t, g.store.saves())
	heard, _ := g.tr.Snapshot(20)
	assert.False(t, heard.IsZero(), "the normal Heard path")
	waitAudited(t, g.store.arrivalStore, 1)
}

func TestFirstHeartbeat_InactiveReaderSavesNothing(t *testing.T) {
	g := newFirstRig(t, true)

	g.send(t, "cs-off", "cs463_heartbeat.json")

	assert.Zero(t, g.saving())
	assert.Empty(t, g.store.saves())
	waitAudited(t, g.store.arrivalStore, 1)
}

func TestFirstHeartbeat_WithoutATrackerSavesNothingAndStillIngests(t *testing.T) {
	g := newFirstRig(t, false)

	g.send(t, "cs-new", "cs463_heartbeat.json")

	assert.Zero(t, g.saving())
	assert.Empty(t, g.store.saves())
	waitAudited(t, g.store.arrivalStore, 1)
}
