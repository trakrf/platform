package topicroute

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/storage"
)

func testLogger() zerolog.Logger { return zerolog.New(io.Discard) }

type fakeLister struct {
	m   map[string]storage.ScanRoute
	err error
}

func (f *fakeLister) ListScanTopics(context.Context) (map[string]storage.ScanRoute, error) {
	return f.m, f.err
}

type fakeMgr struct {
	subs   []string
	unsubs []string
}

func (f *fakeMgr) Subscribe(t string)   { f.subs = append(f.subs, t) }
func (f *fakeMgr) Unsubscribe(t string) { f.unsubs = append(f.unsubs, t) }

func TestReconcile_AddsAndLooksUp(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{
		"org-a/dock-1/reads": {OrgID: 1, ScanDeviceID: 10, DeviceType: "csl_cs463"},
	}}
	mgr := &fakeMgr{}
	r := NewRegistry(l, testLogger())
	r.SetManager(mgr)

	require.NoError(t, r.Reconcile(context.Background()))

	got, ok := r.Lookup("org-a/dock-1/reads")
	assert.True(t, ok)
	assert.Equal(t, 10, got.ScanDeviceID)
	assert.Equal(t, 1, got.OrgID)
	assert.Equal(t, []string{"org-a/dock-1/reads"}, mgr.subs)
	assert.Empty(t, mgr.unsubs)
}

func TestReconcile_RemovesGoneTopics(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{"org-a/d/reads": {OrgID: 1, ScanDeviceID: 1}}}
	mgr := &fakeMgr{}
	r := NewRegistry(l, testLogger())
	r.SetManager(mgr)
	require.NoError(t, r.Reconcile(context.Background()))

	l.m = map[string]storage.ScanRoute{} // device deleted
	require.NoError(t, r.Reconcile(context.Background()))

	_, ok := r.Lookup("org-a/d/reads")
	assert.False(t, ok)
	assert.Equal(t, []string{"org-a/d/reads"}, mgr.unsubs)
}

func TestReconcile_ExpiryUnsubscribesAndReactivationResubscribes(t *testing.T) {
	const topic = "org-a/d/reads"
	l := &fakeLister{m: map[string]storage.ScanRoute{topic: {OrgID: 1, ScanDeviceID: 1}}}
	mgr := &fakeMgr{}
	r := NewRegistry(l, testLogger())
	r.SetManager(mgr)
	require.NoError(t, r.Reconcile(context.Background()))

	// list_active_scan_topics omits an org after its entitlement grace ends.
	l.m = map[string]storage.ScanRoute{}
	require.NoError(t, r.Reconcile(context.Background()))
	assert.Equal(t, []string{topic}, mgr.unsubs, "cutoff must unsubscribe once")
	assert.Empty(t, r.Topics(), "a reconnect must not resubscribe an ineligible topic")

	// A reactivated org returns to the source list; no process restart is needed.
	l.m = map[string]storage.ScanRoute{topic: {OrgID: 1, ScanDeviceID: 1}}
	require.NoError(t, r.Reconcile(context.Background()))
	assert.Equal(t, []string{topic, topic}, mgr.subs)
	assert.Equal(t, []string{topic}, r.Topics())
}

func TestReconcile_NoDeltaIsQuiet(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{"o/d/reads": {ScanDeviceID: 5}}}
	mgr := &fakeMgr{}
	r := NewRegistry(l, testLogger())
	r.SetManager(mgr)
	require.NoError(t, r.Reconcile(context.Background()))
	require.NoError(t, r.Reconcile(context.Background())) // identical second pass

	assert.Equal(t, []string{"o/d/reads"}, mgr.subs) // subscribed exactly once
	assert.Empty(t, mgr.unsubs)
}

func TestReconcile_NoManagerIsMapOnly(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{"o/d/reads": {ScanDeviceID: 5}}}
	r := NewRegistry(l, testLogger()) // no SetManager
	require.NoError(t, r.Reconcile(context.Background()))
	_, ok := r.Lookup("o/d/reads")
	assert.True(t, ok)
}

func TestTopicsSnapshot(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{"a/x/reads": {}, "b/y/reads": {}}}
	r := NewRegistry(l, testLogger())
	require.NoError(t, r.Reconcile(context.Background()))
	assert.ElementsMatch(t, []string{"a/x/reads", "b/y/reads"}, r.Topics())
}

type fakeEntitlement map[int]bool

func (f fakeEntitlement) OrgIsEntitled(_ context.Context, orgID int) (bool, error) {
	return f[orgID], nil
}

// A lapsed org's readers keep publishing into the void once unsubscribed, and
// the reader itself sees no error. Say so at WARN, naming the org, so it does
// not turn into a support call that looks like a bug.
func TestReconcile_WarnsWhenCutoffDropsReaderTopics(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{
		"lapsed/d/reads":  {OrgID: 1, ScanDeviceID: 1},
		"deleted/d/reads": {OrgID: 2, ScanDeviceID: 2},
	}}
	var buf bytes.Buffer
	r := NewRegistry(l, zerolog.New(&buf))
	r.SetManager(&fakeMgr{})
	r.SetEntitlementChecker(fakeEntitlement{1: false, 2: true})
	require.NoError(t, r.Reconcile(context.Background()))
	buf.Reset()

	l.m = map[string]storage.ScanRoute{}
	require.NoError(t, r.Reconcile(context.Background()))

	out := buf.String()
	assert.Contains(t, out, `"level":"warn"`)
	assert.Contains(t, out, `"topic":"lapsed/d/reads"`)
	assert.Contains(t, out, `"org_id":1`)
	assert.NotContains(t, out, `"topic":"deleted/d/reads"`, "a device removed from an entitled org is not a cutoff")
}

func TestRoutes_ReturnsACopy(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{"a/reads": {ScanDeviceID: 1, Name: "one"}}}
	r := NewRegistry(l, testLogger())
	require.NoError(t, r.Reconcile(context.Background()))

	got := r.Routes()
	require.Len(t, got, 1)
	got[0].Name = "changed"
	got = append(got, storage.ScanRoute{ScanDeviceID: 2})

	again := r.Routes()
	require.Len(t, again, 1)
	assert.Equal(t, "one", again[0].Name)
}

func TestReconcile_RunsHookAfterSuccess(t *testing.T) {
	l := &fakeLister{m: map[string]storage.ScanRoute{"a/reads": {ScanDeviceID: 1}}}
	r := NewRegistry(l, testLogger())
	var seen []int
	// Routes() inside the hook proves the registry lock is not held.
	r.SetOnReconcile(func() { seen = append(seen, len(r.Routes())) })

	require.NoError(t, r.Reconcile(context.Background()))
	assert.Equal(t, []int{1}, seen, "hook sees the refreshed routes")

	l.m = map[string]storage.ScanRoute{}
	require.NoError(t, r.Reconcile(context.Background()))
	assert.Equal(t, []int{1, 0}, seen)

	l.err = errors.New("db down")
	require.Error(t, r.Reconcile(context.Background()))
	assert.Equal(t, []int{1, 0}, seen, "a failed reconcile does not run the hook")
}

// gatedLister serves "old" to its first call, which blocks until released after
// it has read, and "new" to the second call.
type gatedLister struct {
	mu         sync.Mutex
	calls      int
	firstRead  chan struct{}
	release    chan struct{}
	secondRead chan struct{}
}

func (g *gatedLister) ListScanTopics(context.Context) (map[string]storage.ScanRoute, error) {
	g.mu.Lock()
	g.calls++
	n := g.calls
	g.mu.Unlock()
	if n == 1 {
		fresh := map[string]storage.ScanRoute{"old": {ScanDeviceID: 1}}
		close(g.firstRead)
		<-g.release
		return fresh, nil
	}
	close(g.secondRead)
	return map[string]storage.ScanRoute{"new": {ScanDeviceID: 2}}, nil
}

func TestReconcile_AnOlderReadCannotReplaceANewerOne(t *testing.T) {
	l := &gatedLister{firstRead: make(chan struct{}), release: make(chan struct{}), secondRead: make(chan struct{})}
	r := NewRegistry(l, testLogger())
	var seen [][]string // the hook runs one at a time, so no lock
	r.SetOnReconcile(func() {
		var topics []string
		for _, rt := range r.Routes() {
			topics = append(topics, map[int]string{1: "old", 2: "new"}[rt.ScanDeviceID])
		}
		seen = append(seen, topics)
	})
	errs := make(chan error, 2)

	go func() { errs <- r.Reconcile(context.Background()) }()
	<-l.firstRead // the first reconcile holds its "old" read
	go func() { errs <- r.Reconcile(context.Background()) }()
	// If the second read starts while the first is blocked, they overlap.
	// Waiting is the point, so the timeout is the passing path.
	overlapped := false
	select {
	case <-l.secondRead:
		overlapped = true
	case <-time.After(100 * time.Millisecond):
	}
	close(l.release)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)

	assert.False(t, overlapped, "the second reconcile waits for the first to finish")
	_, hasOld := r.Lookup("old")
	_, hasNew := r.Lookup("new")
	assert.False(t, hasOld, "the registry holds the routes of the reconcile that read last")
	assert.True(t, hasNew)
	assert.Equal(t, [][]string{{"old"}, {"new"}}, seen, "each hook sees the routes its own reconcile applied")
}
