package presence

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dto "github.com/prometheus/client_model/go"

	"github.com/trakrf/platform/backend/internal/models/scandevice"
)

// fakeClock fires timers only when advanced.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	f  func()
}

func newFakeClock() *fakeClock { return &fakeClock{now: t0} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = append(c.timers, fakeTimer{c.now.Add(d), f})
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	keep := c.timers[:0]
	for _, t := range c.timers {
		if !t.at.After(c.now) {
			due = append(due, t.f)
		} else {
			keep = append(keep, t)
		}
	}
	c.timers = keep
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

type stubTuner struct {
	block map[int]chan struct{} // org → released when closed
}

func (s *stubTuner) Org(ctx context.Context, org int) Overrides {
	if ch, ok := s.block[org]; ok {
		select {
		case <-ch:
		case <-ctx.Done():
		}
	}
	return Overrides{}
}

func (*stubTuner) LocationAgeOut(context.Context, int, int) *time.Duration { return nil }

type stubStored struct {
	rows []StoredLocation
	err  error
}

func (s stubStored) StoredLocations(context.Context, int) ([]StoredLocation, error) {
	return s.rows, s.err
}

func droppedCount(t *testing.T) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, metricMailboxDropped.Write(&m))
	return m.GetCounter().GetValue()
}

func newTestEngine(t *testing.T, tuner tuner, stored StoredSource, mailbox int) (*Engine, *Feed, *fakeClock) {
	t.Helper()
	clk := newFakeClock()
	feed := NewFeed(clk, time.Second)
	log := zerolog.Nop()
	e := NewEngine(EngineConfig{System: System(10*time.Second, 6), Mailbox: mailbox, Clock: clk}, tuner, stored, feed, &log)
	t.Cleanup(e.Stop)
	return e, feed, clk
}

func fixedObs(org, asset, loc, ms int) Observation {
	return Observation{
		OrgID: org, DeviceType: scandevice.DeviceTypeCS463, ReceivedAt: at(ms),
		Reads:  []ObservedRead{{AssetID: asset, ScanPointID: 10 + loc, LocationID: ip(loc), RSSI: -50}},
		Stored: map[int]int{asset: loc},
	}
}

func recv(t *testing.T, ch <-chan Record) Record {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("no record")
		return Record{}
	}
}

func TestEngine_ObservationReachesTheFeed(t *testing.T) {
	e, feed, _ := newTestEngine(t, &stubTuner{}, stubStored{}, 16)
	ch, cancel := feed.Subscribe(1)
	defer cancel()
	e.Observe(fixedObs(1, 100, 5, 0))
	r := recv(t, ch)
	assert.Equal(t, 100, r.AssetID)
	assert.Equal(t, 5, r.LocationID)
	assert.Equal(t, SourceFixedReader, r.Source)
}

func TestEngine_AStalledOrgDoesNotDelayAnother(t *testing.T) {
	release := make(chan struct{})
	e, feed, _ := newTestEngine(t, &stubTuner{block: map[int]chan struct{}{1: release}}, stubStored{}, 16)
	ch2, cancel := feed.Subscribe(2)
	defer cancel()

	e.Observe(fixedObs(1, 100, 5, 0)) // org 1's actor blocks in its tuning lookup
	e.Observe(fixedObs(2, 200, 6, 0))
	assert.Equal(t, 200, recv(t, ch2).AssetID)
	close(release)
}

func TestEngine_OverflowDropsTheOldestObservations(t *testing.T) {
	release := make(chan struct{})
	e, feed, _ := newTestEngine(t, &stubTuner{block: map[int]chan struct{}{1: release}}, stubStored{}, 2)
	ch, cancel := feed.Subscribe(1)
	defer cancel()
	before := droppedCount(t)

	e.Observe(fixedObs(1, 100, 5, 0)) // taken by the actor, which blocks on it
	require.Eventually(t, func() bool { return e.actor(1).Queued() == 0 }, time.Second, time.Millisecond)
	for asset := 101; asset <= 104; asset++ {
		e.Observe(fixedObs(1, asset, 5, 0))
	}
	assert.Equal(t, 2.0, droppedCount(t)-before)

	close(release)
	got := []int{recv(t, ch).AssetID, recv(t, ch).AssetID, recv(t, ch).AssetID}
	assert.Equal(t, []int{100, 103, 104}, got, "101 and 102 were the oldest queued")
}

func TestEngine_SnapshotIsNeverDroppedByAFullMailbox(t *testing.T) {
	release := make(chan struct{})
	e, _, _ := newTestEngine(t, &stubTuner{block: map[int]chan struct{}{1: release}}, stubStored{}, 1)
	e.Observe(fixedObs(1, 100, 5, 0)) // taken by the actor, which blocks on it
	require.Eventually(t, func() bool { return e.actor(1).Queued() == 0 }, time.Second, time.Millisecond)
	for asset := 101; asset < 105; asset++ {
		e.Observe(fixedObs(1, asset, 5, 0)) // the mailbox is full from here on
	}
	done := make(chan []Record)
	go func() {
		recs, err := e.Snapshot(context.Background(), 1)
		assert.NoError(t, err)
		done <- recs
	}()
	close(release)
	select {
	case recs := <-done:
		require.NotEmpty(t, recs)
		assert.Equal(t, 100, recs[0].AssetID, "control runs as soon as the observation in hand is done")
	case <-time.After(2 * time.Second):
		t.Fatal("snapshot never answered")
	}
}

func TestEngine_SnapshotFallsBackToStoredRooms(t *testing.T) {
	stored := stubStored{rows: []StoredLocation{
		{AssetID: 100, LocationID: 5, At: at(-60_000)},
		{AssetID: 300, LocationID: 9, At: at(-120_000)},
	}}
	e, feed, _ := newTestEngine(t, &stubTuner{}, stored, 16)
	ch, cancel := feed.Subscribe(1)
	defer cancel()

	recs, err := e.Snapshot(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, recs, 2, "after a restart the first frame is never empty")
	assert.Equal(t, Record{Kind: KindPosition, OrgID: 1, AssetID: 100, ObservedAt: at(-60_000), Source: SourceStored, LocationID: 5, StoredLocationID: ip(5)}, recs[0])

	e.Observe(fixedObs(1, 100, 6, 0))
	recv(t, ch)
	recs, err = e.Snapshot(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, recs, 2)
	assert.Equal(t, SourceFixedReader, recs[0].Source, "heard since: live wins")
	assert.Equal(t, 6, recs[0].LocationID)
	assert.Equal(t, SourceStored, recs[1].Source)
}

func TestEngine_SnapshotStoredLookupError(t *testing.T) {
	e, _, _ := newTestEngine(t, &stubTuner{}, stubStored{err: errors.New("db down")}, 16)
	_, err := e.Snapshot(context.Background(), 1)
	assert.Error(t, err)
}

func TestEngine_AgeOutTickGoesThroughTheMailbox(t *testing.T) {
	e, feed, clk := newTestEngine(t, &stubTuner{}, stubStored{}, 16)
	ch, cancel := feed.Subscribe(1)
	defer cancel()
	e.Observe(fixedObs(1, 100, 5, 0))
	recv(t, ch)

	clk.Advance(61 * time.Second)
	r := recv(t, ch)
	assert.Equal(t, KindNotHeard, r.Kind)
	assert.Equal(t, 5, r.LocationID)
}

func TestEngine_StopDropsTheMailbox(t *testing.T) {
	e, feed, _ := newTestEngine(t, &stubTuner{}, stubStored{}, 16)
	ch, cancel := feed.Subscribe(1)
	defer cancel()
	e.Stop()
	e.Observe(fixedObs(1, 100, 5, 0))
	select {
	case r := <-ch:
		t.Fatalf("observation after stop was processed: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	_, err := e.Snapshot(context.Background(), 1)
	assert.ErrorIs(t, err, ErrStopped)
}
