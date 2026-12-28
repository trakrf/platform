package inbox

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const waitFor = time.Second

func recv(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		require.True(t, ok, "channel closed, want an event")
		return ev
	case <-time.After(waitFor):
		t.Fatal("timed out waiting for an event")
		return Event{}
	}
}

// sub subscribes and fails the test if the broker refuses.
func sub(t *testing.T, b *Broker, orgID, userID int) *Subscription {
	t.Helper()
	s, err := b.Subscribe(orgID, userID)
	require.NoError(t, err)
	return s
}

// awaitClosed waits for s.C to close, draining anything buffered first, and
// returns the reason it closed.
func awaitClosed(t *testing.T, s *Subscription) CloseReason {
	t.Helper()
	deadline := time.After(waitFor)
	for {
		select {
		case _, ok := <-s.C:
			if !ok {
				return s.Reason()
			}
		case <-deadline:
			t.Fatal("timed out waiting for the channel to close")
			return CloseNone
		}
	}
}

func assertNothing(t *testing.T, ch <-chan Event) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		t.Fatalf("want nothing, got event %+v (open=%v)", ev, ok)
	default:
	}
}

func TestBroker_DeliversOnlyToSameOrgAndUser(t *testing.T) {
	b := NewBroker()
	mine := sub(t, b, 1, 10)
	defer mine.Cancel()
	otherUser := sub(t, b, 1, 11)
	defer otherUser.Cancel()
	otherOrg := sub(t, b, 2, 10)
	defer otherOrg.Cancel()

	b.Publish(1, 10, Event{Type: EventCreated, Data: []byte(`{"id":1}`)})

	ev := recv(t, mine.C)
	assert.Equal(t, EventCreated, ev.Type)
	assert.Equal(t, `{"id":1}`, string(ev.Data))
	assertNothing(t, otherUser.C)
	assertNothing(t, otherOrg.C)
}

func TestBroker_TwoStreamsOfOneMemberBothReceive(t *testing.T) {
	b := NewBroker()
	a := sub(t, b, 1, 10)
	defer a.Cancel()
	c := sub(t, b, 1, 10)
	defer c.Cancel()

	b.Publish(1, 10, Event{Type: EventViewed})

	assert.Equal(t, EventViewed, recv(t, a.C).Type)
	assert.Equal(t, EventViewed, recv(t, c.C).Type)
}

func TestBroker_OverflowClosesTheSubscriber(t *testing.T) {
	b := NewBroker()
	s := sub(t, b, 1, 10)
	ch, cancel := s.C, s.Cancel

	for i := 0; i < clientBuffer+1; i++ {
		b.Publish(1, 10, Event{Type: EventCreated})
	}

	// The buffered events drain, then the channel reports closed.
	for i := 0; i < clientBuffer; i++ {
		recv(t, ch)
	}
	select {
	case _, ok := <-ch:
		assert.False(t, ok, "want the channel closed after overflow")
	case <-time.After(waitFor):
		t.Fatal("timed out waiting for the channel to close")
	}
	assert.Equal(t, CloseOverflow, s.Reason())

	assert.NotPanics(t, func() { b.Publish(1, 10, Event{Type: EventCreated}) })
	assert.NotPanics(t, cancel)
	assert.Empty(t, b.subs, "an emptied member entry is dropped")
}

func TestBroker_CancelIsIdempotentAndStopsDelivery(t *testing.T) {
	b := NewBroker()
	s := sub(t, b, 1, 10)
	ch, cancel := s.C, s.Cancel
	assert.Equal(t, CloseNone, s.Reason(), "open")
	cancel()
	assert.NotPanics(t, cancel)
	assert.Equal(t, CloseCancelled, s.Reason())

	b.Publish(1, 10, Event{Type: EventCreated})

	_, ok := <-ch
	assert.False(t, ok, "a cancelled channel is closed and gets nothing")
	assert.Empty(t, b.subs)
}

func TestBroker_PublishDoesNotBlockOnAStuckSubscriber(t *testing.T) {
	b := NewBroker()
	defer sub(t, b, 1, 10).Cancel() // never read

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < clientBuffer*4; i++ {
			b.Publish(1, 10, Event{Type: EventCreated})
		}
	}()
	select {
	case <-done:
	case <-time.After(waitFor):
		t.Fatal("Publish blocked on a subscriber that does not read")
	}
}

func TestBroker_ConcurrentSubscribeCancelPublish(t *testing.T) {
	b := NewBroker()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s, err := b.Subscribe(1, 10)
				if err != nil {
					t.Errorf("subscribe: %v", err)
					return
				}
				select {
				case <-s.C:
				default:
				}
				s.Cancel()
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				b.Publish(1, 10, Event{Type: EventCreated})
			}
		}()
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent subscribe/cancel/publish did not finish")
	}
	assert.Empty(t, b.subs)
}

func TestBroker_OpeningOneStreamTooManyClosesTheOldest(t *testing.T) {
	b := NewBroker()
	subs := make([]*Subscription, 0, maxStreamsPerMember+1)
	for i := 0; i < maxStreamsPerMember+1; i++ {
		subs = append(subs, sub(t, b, 1, 10))
	}
	other := sub(t, b, 1, 11) // another member is unaffected
	defer other.Cancel()

	assert.Equal(t, CloseEvicted, awaitClosed(t, subs[0]), "the oldest stream is evicted")
	assert.Len(t, b.subs[key{orgID: 1, userID: 10}], maxStreamsPerMember)

	b.Publish(1, 10, Event{Type: EventCreated})
	for _, s := range subs[1:] { // the other 15 and the new one
		assert.Equal(t, EventCreated, recv(t, s.C).Type)
		assert.Equal(t, CloseNone, s.Reason())
	}
	assertNothing(t, other.C)

	// The evicted stream's Cancel is a no-op and keeps its reason.
	for _, s := range subs {
		assert.NotPanics(t, s.Cancel)
	}
	assert.Equal(t, CloseEvicted, subs[0].Reason())
	assert.Len(t, b.subs, 1, "only the other member remains")
}

func TestBroker_ConcurrentSubscribersNeverExceedTheCap(t *testing.T) {
	b := NewBroker()
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		maxOpen int
	)
	openNow := func() int {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.subs[key{orgID: 1, userID: 10}])
	}
	for i := 0; i < 4*maxStreamsPerMember; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				s, err := b.Subscribe(1, 10)
				if err != nil {
					t.Errorf("subscribe: %v", err)
					return
				}
				n := openNow()
				mu.Lock()
				maxOpen = max(maxOpen, n)
				mu.Unlock()

				b.Publish(1, 10, Event{Type: EventCreated})
				select {
				case <-s.C:
				default:
				}
				s.Cancel()
			}
		}()
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent subscribers did not finish")
	}
	assert.LessOrEqual(t, maxOpen, maxStreamsPerMember)
	assert.Empty(t, b.subs)
}

func TestBroker_CloseEndsEveryStreamAndRefusesNewOnes(t *testing.T) {
	b := NewBroker()
	a := sub(t, b, 1, 10)
	c := sub(t, b, 2, 20)

	b.Close()

	for _, s := range []*Subscription{a, c} {
		assert.Equal(t, CloseShutdown, awaitClosed(t, s))
	}
	assert.Empty(t, b.subs)

	_, err := b.Subscribe(1, 10)
	assert.ErrorIs(t, err, ErrClosed)
	assert.NotPanics(t, b.Close)
	assert.NotPanics(t, a.Cancel)
	assert.NotPanics(t, c.Cancel)
	assert.Equal(t, CloseShutdown, a.Reason(), "Cancel after Close keeps the reason")
	assert.NotPanics(t, func() { b.Publish(1, 10, Event{Type: EventCreated}) })
}

func TestBroker_CloseRacesSubscribePublishCancel(t *testing.T) {
	b := NewBroker()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s, err := b.Subscribe(1, 10)
				b.Publish(1, 10, Event{Type: EventCreated})
				if err == nil {
					_ = s.Reason()
					s.Cancel()
				}
			}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); b.Close() }()

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close racing subscribers did not finish")
	}
	_, err := b.Subscribe(1, 10)
	assert.ErrorIs(t, err, ErrClosed)
	assert.Empty(t, b.subs)
}
