package ingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/models/scanread"
	"github.com/trakrf/platform/backend/internal/services/topicroute"
	"github.com/trakrf/platform/backend/internal/storage"
)

type recordedLiveness struct {
	events *eventLog
	resume []time.Time
	heard  []heardCall
	orgs   func() int // optional: org pipelines started when Heard runs
}

type heardCall struct {
	id   int
	at   time.Time
	orgs int
}

func (r *recordedLiveness) Heard(id int, now time.Time) {
	c := heardCall{id: id, at: now}
	if r.orgs != nil {
		c.orgs = r.orgs()
	}
	r.heard = append(r.heard, c)
}

func (r *recordedLiveness) Pause() { r.events.add("pause") }
func (r *recordedLiveness) Resume(now time.Time) {
	r.events.add("resume")
	r.resume = append(r.resume, now)
}

// subscribeClient is a broker that accepts every subscribe.
type subscribeClient struct {
	mqtt.Client
	events *eventLog
	err    error
	closed bool // the connection dropped after the subscribe
	hung   bool // the broker never acks the subscribe
}

func (c subscribeClient) IsConnectionOpen() bool { return !c.closed }

func (c subscribeClient) SubscribeMultiple(map[string]byte, mqtt.MessageHandler) mqtt.Token {
	c.events.add("subscribe")
	if c.hung {
		return hungToken{}
	}
	return doneToken{err: c.err}
}

// stateClient reports whether the connection is open.
type stateClient struct {
	mqtt.Client
	open bool
}

func (c stateClient) IsConnectionOpen() bool { return c.open }

type doneToken struct {
	mqtt.Token
	err error
}

func (t doneToken) Wait() bool                     { return true }
func (t doneToken) WaitTimeout(time.Duration) bool { return true }
func (t doneToken) Error() error                   { return t.err }

func newLivenessSubscriber(t *testing.T, topics routes) (*Subscriber, *recordedLiveness) {
	t.Helper()
	log := zerolog.Nop()
	reg := topicroute.NewRegistry(topics, log)
	require.NoError(t, reg.Reconcile(context.Background()))
	l := &recordedLiveness{events: &eventLog{}}
	s := &Subscriber{registry: reg, log: log}
	s.SetLiveness(l)
	return s, l
}

func TestOnConnectionLost_PausesTheTracker(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)

	s.onConnectionLost(stateClient{open: false}, errors.New("broker gone"))

	assert.Equal(t, []string{"pause"}, l.events.events, "not open: the coming connect resumes")
}

func TestOnConnectionLost_ResumesWhenTheReconnectAlreadyWon(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)

	s.onConnectionLost(stateClient{open: true}, errors.New("broker gone"))

	assert.Equal(t, []string{"pause", "resume"}, l.events.events, "the late pause is undone")
}

func TestOnConnect_ResumesTheTrackerAtConnectTime(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)
	before := time.Now()

	s.onConnect(stateClient{open: true})

	assert.Equal(t, []string{"resume"}, l.events.events, "no topics: nothing to wait for")
	require.Len(t, l.resume, 1)
	assert.False(t, l.resume[0].Before(before))
}

func TestOnConnect_ResumesAfterTheTopicsAreSubscribed(t *testing.T) {
	s, l := newLivenessSubscriber(t, routes{"t1": {OrgID: 1, ScanDeviceID: 1, DeviceType: scandevice.DeviceTypeCS463}})

	s.onConnect(subscribeClient{events: l.events})

	assert.Equal(t, []string{"subscribe", "resume"}, l.events.events)
}

func TestOnConnect_DoesNotResumeWhenTheConnectionDroppedAgain(t *testing.T) {
	s, l := newLivenessSubscriber(t, routes{"t1": {OrgID: 1, ScanDeviceID: 1, DeviceType: scandevice.DeviceTypeCS463}})

	s.onConnect(subscribeClient{events: l.events, closed: true})

	assert.Equal(t, []string{"subscribe"}, l.events.events, "a late handler must not undo the pause")
}

// droppingClient is open when the connect handler checks, but the connection
// drops right then: the lost handler runs on its own goroutine, as paho runs it.
type droppingClient struct {
	mqtt.Client
	s    *Subscriber
	lost chan struct{}
}

func (c droppingClient) IsConnectionOpen() bool {
	go func() {
		c.s.onConnectionLost(stateClient{open: false}, errors.New("broker gone"))
		close(c.lost)
	}()
	// Give the lost handler time to finish, if nothing holds it back.
	select {
	case <-c.lost:
	case <-time.After(100 * time.Millisecond):
	}
	return true
}

func TestOnConnect_ALostConnectionDuringTheCheckIsNotUndone(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)
	c := droppingClient{s: s, lost: make(chan struct{})}

	s.onConnect(c)
	<-c.lost

	assert.Equal(t, []string{"resume", "pause"}, l.events.events, "the pause comes last: no timer runs with no broker")
}

func TestOnConnect_ResumesEvenWhenTheSubscribeFails(t *testing.T) {
	s, l := newLivenessSubscriber(t, routes{"t1": {OrgID: 1, ScanDeviceID: 1, DeviceType: scandevice.DeviceTypeCS463}})

	s.onConnect(subscribeClient{events: l.events, err: errors.New("refused")})

	assert.Equal(t, []string{"subscribe", "resume"}, l.events.events, "a bad filter fails every connect: the devices must still be able to go silent")
}

func TestOnConnect_ResumesWhenTheBrokerNeverAcksTheSubscribe(t *testing.T) {
	old := brokerWaitTimeout
	brokerWaitTimeout = time.Millisecond
	t.Cleanup(func() { brokerWaitTimeout = old })
	s, l := newLivenessSubscriber(t, routes{"t1": {OrgID: 1, ScanDeviceID: 1, DeviceType: scandevice.DeviceTypeCS463}})
	var buf lockedBuffer
	s.log = zerolog.New(&buf)

	done := make(chan struct{})
	go func() { s.onConnect(subscribeClient{events: l.events, hung: true}); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("onConnect still waits for the broker")
	}

	assert.Equal(t, []string{"subscribe", "resume"}, l.events.events, "no ack must not leave every device paused")
	assert.Contains(t, buf.String(), `"error":"context deadline exceeded"`)
	assert.Contains(t, buf.String(), `"message":"bulk subscribe failed"`)
}

func TestStop_PausesTheTracker(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)

	s.Stop()
	s.Stop()

	assert.Equal(t, []string{"pause", "pause"}, l.events.events, "paho does not call the lost handler for Disconnect")
}

// The open check and the resume are one step under mu, so Stop runs before a
// late handler's step or after it, never between.
func TestStop_ALateConnectDoesNotResume(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)

	s.Stop()
	s.onConnect(stateClient{open: true})

	assert.Equal(t, []string{"pause"}, l.events.events, "a stopped subscriber stays paused")
}

func TestStop_ALateConnectionLostDoesNotResume(t *testing.T) {
	s, l := newLivenessSubscriber(t, nil)

	s.Stop()
	s.onConnectionLost(stateClient{open: true}, errors.New("broker gone"))

	assert.Equal(t, []string{"pause", "pause"}, l.events.events, "a stopped subscriber stays paused")
}

func TestStop_AnExpiryCheckAfterwardsChangesNothing(t *testing.T) {
	now := time.Unix(1000, 0)
	gens := map[int]uint64{}
	var events []liveness.Event
	tr := liveness.New(
		func() time.Time { return now },
		func(_ time.Duration, id int, gen uint64) { gens[id] = gen },
		func(e liveness.Event) { events = append(events, e) },
	)
	tr.Sync([]liveness.Device{{ID: 1, Threshold: time.Minute}})
	s := &Subscriber{log: zerolog.Nop()}
	s.SetLiveness(tr)

	s.Stop()
	now = now.Add(time.Hour)
	tr.Expire(1, gens[1]) // the timer that was armed before Stop fires

	assert.Empty(t, events)
}

func TestConnectionHandlers_WithoutATrackerDoNotPanic(t *testing.T) {
	log := zerolog.Nop()
	s := &Subscriber{registry: topicroute.NewRegistry(nil, log), log: log}

	assert.NotPanics(t, func() {
		s.onConnectionLost(nil, errors.New("broker gone"))
		s.onConnect(nil)
	})
}

// topicMessage is a message on any topic with any payload.
type topicMessage struct {
	mqtt.Message
	topic   string
	payload []byte
}

func (m topicMessage) Topic() string   { return m.topic }
func (m topicMessage) Payload() []byte { return m.payload }

// arrivalStore is an actorStore that keeps the receivedAt of each persisted scan.
type arrivalStore struct {
	*actorStore
	mu sync.Mutex
	at []time.Time
}

func (a *arrivalStore) PersistReads(ctx context.Context, orgID, dev int, id int64, at time.Time, reads []scanread.Read) (storage.PersistResult, error) {
	a.mu.Lock()
	a.at = append(a.at, at)
	a.mu.Unlock()
	return a.actorStore.PersistReads(ctx, orgID, dev, id, at, reads)
}

func (a *arrivalStore) arrivals() []time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]time.Time(nil), a.at...)
}

// newHeardSubscriber registers one device of each liveness case in org 1. Any
// other topic is a registry miss. l may be nil: no tracker.
func newHeardSubscriber(t *testing.T, l *recordedLiveness) (*Subscriber, *arrivalStore) {
	t.Helper()
	log := zerolog.Nop()
	first := time.Now().Add(-time.Hour)
	reg := topicroute.NewRegistry(routes{
		"gw":     {OrgID: 1, ScanDeviceID: 10, DeviceType: scandevice.DeviceTypeGLS10, IsActive: true},
		"gw-off": {OrgID: 1, ScanDeviceID: 11, DeviceType: scandevice.DeviceTypeGLS10},
		"cs":     {OrgID: 1, ScanDeviceID: 20, DeviceType: scandevice.DeviceTypeCS463, IsActive: true, FirstHeartbeatAt: &first},
		"cs-new": {OrgID: 1, ScanDeviceID: 21, DeviceType: scandevice.DeviceTypeCS463, IsActive: true},
	}, log)
	require.NoError(t, reg.Reconcile(context.Background()))
	store := &arrivalStore{actorStore: newActorStore()}
	s := &Subscriber{store: store, registry: reg, log: log}
	if l != nil {
		l.orgs = func() int {
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.orgs)
		}
		s.SetLiveness(l)
	}
	t.Cleanup(s.Stop)
	return s, store
}

// waitAudited waits until n messages reached an actor: ingest is unchanged.
func waitAudited(t *testing.T, store *arrivalStore, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return store.auditCount() == n }, time.Second, time.Millisecond)
}

func heardIDs(l *recordedLiveness) []int {
	ids := []int{}
	for _, c := range l.heard {
		ids = append(ids, c.id)
	}
	return ids
}

func TestHandleMessage_GatewayMessageIsHeard(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "gw", payload: loadFixture(t, "gls10_read.json")})

	assert.Equal(t, []int{10}, heardIDs(l))
	waitAudited(t, store, 1)
}

func TestHandleMessage_CS463ReadIsNotHeard(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "cs", payload: loadFixture(t, "cs463_read.json")})

	assert.Empty(t, l.heard, "a read says nothing about the reader's health")
	waitAudited(t, store, 1)
}

func TestHandleMessage_CS463HeartbeatIsHeard(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "cs", payload: loadFixture(t, "cs463_heartbeat.json")})

	assert.Equal(t, []int{20}, heardIDs(l))
	waitAudited(t, store, 1)
}

func TestHandleMessage_InactiveGatewayIsNotHeard(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "gw-off", payload: loadFixture(t, "gls10_read.json")})

	assert.Empty(t, l.heard)
	waitAudited(t, store, 1)
}

func TestHandleMessage_HeartbeatOfAReaderNotYetTrackedIsNotHeard(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "cs-new", payload: loadFixture(t, "cs463_heartbeat.json")})

	assert.Empty(t, l.heard, "no first heartbeat on record: not tracked")
	waitAudited(t, store, 1)
}

func TestHandleMessage_RegistryMissIsNotHeard(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "org7", payload: loadFixture(t, "cs463_heartbeat.json")})

	assert.Empty(t, l.heard, "the route is not known on the callback")
	waitAudited(t, store, 1)
}

func TestHandleMessage_HeardAtArrivalBeforeTheQueue(t *testing.T) {
	l := &recordedLiveness{events: &eventLog{}}
	s, store := newHeardSubscriber(t, l)

	s.handleMessage(nil, topicMessage{topic: "gw", payload: loadFixture(t, "gls10_read.json")})

	require.Len(t, l.heard, 1)
	assert.Zero(t, l.heard[0].orgs, "Heard runs before the job is queued")
	require.Eventually(t, func() bool { return len(store.arrivals()) == 1 }, time.Second, time.Millisecond)
	assert.True(t, l.heard[0].at.Equal(store.arrivals()[0]), "the time the reads are judged at")
}

func TestHandleMessage_WithoutATrackerStillIngests(t *testing.T) {
	s, store := newHeardSubscriber(t, nil)

	assert.NotPanics(t, func() {
		s.handleMessage(nil, topicMessage{topic: "gw", payload: loadFixture(t, "gls10_read.json")})
	})
	waitAudited(t, store, 1)
}
