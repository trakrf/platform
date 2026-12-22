package ingest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	dto "github.com/prometheus/client_model/go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/arbitration"
	"github.com/trakrf/platform/backend/internal/detection"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/models/scanread"
	"github.com/trakrf/platform/backend/internal/services/topicroute"
	"github.com/trakrf/platform/backend/internal/storage"
)

// orgMessage is a CS463 message on topic "org<N>" whose single read's EPC is
// its id, so the store can tell messages apart.
type orgMessage struct {
	mqtt.Message
	org int
	id  string
}

func (m orgMessage) Topic() string { return fmt.Sprintf("org%d", m.org) }
func (m orgMessage) Payload() []byte {
	return []byte(`{"tags":[{"epc":"` + m.id + `","antennaPort":1,"rssi":-50,"timeStampOfRead":1}]}`)
}

// actorStore is a scanStore safe for the actors' concurrent use. A topic
// "org<N>" resolves to org N. A scan of org N waits while hold[N] is open, and
// announces that it started on started.
type actorStore struct {
	mu        sync.Mutex
	audits    int
	persisted []string // EPCs, in the order their scans ran
	hold      map[int]chan struct{}
	started   chan int
}

func newActorStore() *actorStore {
	return &actorStore{hold: map[int]chan struct{}{}, started: make(chan int, 16)}
}

func (a *actorStore) InsertRawTagScan(context.Context, string, []byte) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.audits++
	return int64(a.audits), nil
}

func (a *actorStore) ResolveScanTopic(_ context.Context, topic string) (storage.ScanRoute, bool, error) {
	var org int
	if _, err := fmt.Sscanf(topic, "org%d", &org); err != nil {
		return storage.ScanRoute{}, false, nil
	}
	return storage.ScanRoute{OrgID: org, ScanDeviceID: org, DeviceType: scandevice.DeviceTypeCS463}, true, nil
}

func (a *actorStore) PersistReads(_ context.Context, orgID, _ int, _ int64, _ time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	a.started <- orgID
	a.mu.Lock()
	hold := a.hold[orgID]
	a.mu.Unlock()
	if hold != nil {
		<-hold
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range reads {
		a.persisted = append(a.persisted, strings.ToLower(r.EPC))
	}
	return storage.PersistResult{}, nil
}

func (a *actorStore) PersistReadsDetect(context.Context, int, int, int64, time.Time, []scanread.Read, storage.DetectFunc) (storage.PersistResult, error) {
	panic("no detector in these tests")
}

func (a *actorStore) PersistReadsArbitrated(context.Context, int, int, int64, time.Time, []scanread.Read, storage.ArbitrateFunc, storage.DetectFunc) (storage.PersistResult, error) {
	panic("no arbiter in these tests")
}

func (a *actorStore) MarkFirstHeartbeat(context.Context, int, int, time.Time) error { return nil }

func (a *actorStore) stall(org int) chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := make(chan struct{})
	a.hold[org] = c
	return c
}

func (a *actorStore) got() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.persisted...)
}

func (a *actorStore) auditCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.audits
}

// routes is a TopicLister for the registry.
type routes map[string]storage.ScanRoute

func (r routes) ListScanTopics(context.Context) (map[string]storage.ScanRoute, error) { return r, nil }

// newActorSubscriber registers topics org1 and org2 with the registry; any
// other org's topic is a registry miss.
func newActorSubscriber(t *testing.T, store *actorStore, mailbox int) *Subscriber {
	t.Helper()
	log := zerolog.Nop()
	reg := topicroute.NewRegistry(routes{
		"org1": {OrgID: 1, ScanDeviceID: 1, DeviceType: scandevice.DeviceTypeCS463},
		"org2": {OrgID: 2, ScanDeviceID: 2, DeviceType: scandevice.DeviceTypeCS463},
	}, log)
	require.NoError(t, reg.Reconcile(context.Background()))
	s := &Subscriber{store: store, registry: reg, mailbox: mailbox, log: log}
	t.Cleanup(s.Stop)
	return s
}

func waitStarted(t *testing.T, store *actorStore, org int) {
	t.Helper()
	select {
	case got := <-store.started:
		require.Equal(t, org, got)
	case <-time.After(time.Second):
		t.Fatalf("org %d's scan never started", org)
	}
}

func orgDrops(t *testing.T, org string) float64 { return drops(t, org, "overflow") }

func drops(t *testing.T, org, reason string) float64 {
	t.Helper()
	m := &dto.Metric{}
	require.NoError(t, metricMailboxDropped.WithLabelValues("org", org, reason).Write(m))
	return m.GetCounter().GetValue()
}

func TestActors_StalledOrgDoesNotDelayAnotherOrgsReads(t *testing.T) {
	store := newActorStore()
	release := store.stall(1)
	s := newActorSubscriber(t, store, 0)

	s.handleMessage(nil, orgMessage{org: 1, id: "a1"})
	waitStarted(t, store, 1)
	s.handleMessage(nil, orgMessage{org: 1, id: "a2"}) // queues behind the stall
	s.handleMessage(nil, orgMessage{org: 2, id: "b1"})

	require.Eventually(t, func() bool { return assert.ObjectsAreEqual([]string{"b1"}, store.got()) },
		time.Second, time.Millisecond, "org 2's read is stored while org 1 is stalled")

	close(release)
	require.Eventually(t, func() bool { return len(store.got()) == 3 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"b1", "a1", "a2"}, store.got(), "org 1's reads kept their order")
}

func TestActors_OverflowDropsTheOldestMessageAndCountsIt(t *testing.T) {
	store := newActorStore()
	release := store.stall(1)
	s := newActorSubscriber(t, store, 2)
	before, otherBefore := orgDrops(t, "1"), orgDrops(t, "2")

	s.handleMessage(nil, orgMessage{org: 1, id: "a0"})
	waitStarted(t, store, 1)
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		s.handleMessage(nil, orgMessage{org: 1, id: id})
	}
	assert.Equal(t, 2.0, orgDrops(t, "1")-before, "the drops are counted against the org that overflowed")
	assert.Equal(t, 0.0, orgDrops(t, "2")-otherBefore)

	close(release)
	require.Eventually(t, func() bool { return len(store.got()) == 3 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"a0", "a3", "a4"}, store.got(), "the two oldest waiting were dropped")
	assert.Equal(t, 3, store.auditCount(), "a dropped message is never audited: it was never handled")
}

func TestActors_MessageQueuedPastMaxLagIsDroppedAndCounted(t *testing.T) {
	store := newActorStore()
	release := store.stall(1)
	s := newActorSubscriber(t, store, 0)
	s.maxLag = 50 * time.Millisecond
	before, otherBefore := drops(t, "1", "stale"), drops(t, "2", "stale")

	s.handleMessage(nil, orgMessage{org: 1, id: "a0"})
	waitStarted(t, store, 1)
	s.handleMessage(nil, orgMessage{org: 1, id: "a1"}) // waits behind the stall past maxLag
	time.Sleep(2 * s.maxLag)
	close(release)
	s.handleMessage(nil, orgMessage{org: 1, id: "a2"}) // arrives after the stall: fresh
	s.handleMessage(nil, orgMessage{org: 2, id: "b0"})

	require.Eventually(t, func() bool { return len(store.got()) == 3 }, time.Second, time.Millisecond)
	assert.ElementsMatch(t, []string{"a0", "a2", "b0"}, store.got(), "the stale a1 was skipped")
	assert.Equal(t, 1.0, drops(t, "1", "stale")-before, "counted against the org that lagged")
	assert.Equal(t, 0.0, drops(t, "2", "stale")-otherBefore)
	assert.Equal(t, 3, store.auditCount(), "a stale message is never audited")
}

func TestActors_RegistryMissIsAuditedOnceAndReachesItsOrg(t *testing.T) {
	store := newActorStore()
	s := newActorSubscriber(t, store, 0)

	s.handleMessage(nil, orgMessage{org: 7, id: "c1"})

	require.Eventually(t, func() bool { return len(store.got()) == 1 }, time.Second, time.Millisecond)
	assert.Equal(t, []string{"c1"}, store.got())
	assert.Equal(t, 1, store.auditCount())
}

func TestActors_StopDropsEveryMailbox(t *testing.T) {
	store := newActorStore()
	release := store.stall(1)
	s := newActorSubscriber(t, store, 0)

	s.handleMessage(nil, orgMessage{org: 1, id: "a1"})
	waitStarted(t, store, 1)
	s.handleMessage(nil, orgMessage{org: 1, id: "a2"})
	s.Stop()
	close(release)
	s.handleMessage(nil, orgMessage{org: 2, id: "b1"})
	s.handleMessage(nil, orgMessage{org: 7, id: "c1"})

	require.Eventually(t, func() bool { return len(store.got()) == 1 }, time.Second, time.Millisecond)
	assert.Never(t, func() bool { return len(store.got()) > 1 }, 50*time.Millisecond, time.Millisecond,
		"the message in hand finished; nothing queued or later ran")
	assert.Equal(t, []string{"a1"}, store.got())
}

// detectStore sends the detector path (a non-nil Detector routes a scan to
// PersistReadsDetect) through actorStore's PersistReads, so it is recorded.
type detectStore struct{ *actorStore }

func (d detectStore) PersistReadsDetect(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read, _ storage.DetectFunc) (storage.PersistResult, error) {
	return d.actorStore.PersistReads(ctx, orgID, scanDeviceID, tagScanID, receivedAt, reads)
}

// L1 (TRA-1420): the stateful stages are built once per org, by that org's
// actor, and never shared. A subscriber that built them once and handed the
// same instance to every org would pass the other tests.
func TestActors_EachOrgBuildsAndKeepsItsOwnStages(t *testing.T) {
	store := newActorStore()
	s := newActorSubscriber(t, store, 8)
	s.store = detectStore{store}

	log := zerolog.Nop()
	var mu sync.Mutex
	var built []*detection.Pipeline
	s.SetStages(func() Stages {
		p := detection.NewPipeline(&log)
		mu.Lock()
		built = append(built, p)
		mu.Unlock()
		return Stages{Detector: p}
	}, arbitration.Config{})

	s.handleMessage(nil, orgMessage{org: 1, id: "a1"})
	s.handleMessage(nil, orgMessage{org: 2, id: "b1"})
	s.handleMessage(nil, orgMessage{org: 1, id: "a2"})
	require.Eventually(t, func() bool { return len(store.got()) == 3 }, time.Second, 5*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, built, 2, "one set of stages per org, not per message")
	s.mu.Lock()
	org1, org2 := s.orgs[1].stages.Detector, s.orgs[2].stages.Detector
	s.mu.Unlock()
	require.NotNil(t, org1)
	require.NotNil(t, org2)
	assert.NotSame(t, org1, org2, "two orgs must not share a detector")
	assert.ElementsMatch(t, built, []*detection.Pipeline{org1, org2}, "each org keeps the stages built for it")
}

// timedStore records the receivedAt each read was persisted with.
type timedStore struct {
	*actorStore
	mu sync.Mutex
	at map[string]time.Time
}

func (ts *timedStore) PersistReads(ctx context.Context, orgID, scanDeviceID int, tagScanID int64, receivedAt time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	ts.mu.Lock()
	for _, r := range reads {
		ts.at[strings.ToLower(r.EPC)] = receivedAt
	}
	ts.mu.Unlock()
	return ts.actorStore.PersistReads(ctx, orgID, scanDeviceID, tagScanID, receivedAt, reads)
}

// L2 (TRA-1420): receivedAt is stamped when the message arrives, so time spent
// waiting in a mailbox never shifts the server time its reads are judged at.
func TestActors_ReceivedAtIsArrivalTimeNotProcessingTime(t *testing.T) {
	store := newActorStore()
	ts := &timedStore{actorStore: store, at: map[string]time.Time{}}
	s := newActorSubscriber(t, store, 8)
	s.store = ts

	release := store.stall(1)
	s.handleMessage(nil, orgMessage{org: 1, id: "a1"})
	waitStarted(t, store, 1)

	arrived := time.Now()
	s.handleMessage(nil, orgMessage{org: 1, id: "a2"}) // queues behind the stall
	const queued = 200 * time.Millisecond
	time.Sleep(queued)
	close(release)

	require.Eventually(t, func() bool { return len(store.got()) == 2 }, time.Second, 5*time.Millisecond)
	ts.mu.Lock()
	got, ok := ts.at["a2"]
	ts.mu.Unlock()
	require.True(t, ok, "a2 was persisted")
	assert.WithinDuration(t, arrived, got, queued/4,
		"a2 is stamped when it arrived, not when its org's actor reached it %s later", queued)
}
