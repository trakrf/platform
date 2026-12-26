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
func sub(t *testing.T, b *Broker, orgID, userID int) (<-chan Event, func()) {
	t.Helper()
	ch, cancel, err := b.Subscribe(orgID, userID)
	require.NoError(t, err)
	return ch, cancel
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
	mine, c1 := sub(t, b, 1, 10)
	defer c1()
	otherUser, c2 := sub(t, b, 1, 11)
	defer c2()
	otherOrg, c3 := sub(t, b, 2, 10)
	defer c3()

	b.Publish(1, 10, Event{Type: EventCreated, Data: []byte(`{"id":1}`)})

	ev := recv(t, mine)
	assert.Equal(t, EventCreated, ev.Type)
	assert.Equal(t, `{"id":1}`, string(ev.Data))
	assertNothing(t, otherUser)
	assertNothing(t, otherOrg)
}

func TestBroker_TwoStreamsOfOneMemberBothReceive(t *testing.T) {
	b := NewBroker()
	a, ca := sub(t, b, 1, 10)
	defer ca()
	c, cc := sub(t, b, 1, 10)
	defer cc()

	b.Publish(1, 10, Event{Type: EventViewed})

	assert.Equal(t, EventViewed, recv(t, a).Type)
	assert.Equal(t, EventViewed, recv(t, c).Type)
}

func TestBroker_OverflowClosesTheSubscriber(t *testing.T) {
	b := NewBroker()
	ch, cancel := sub(t, b, 1, 10)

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

	assert.NotPanics(t, func() { b.Publish(1, 10, Event{Type: EventCreated}) })
	assert.NotPanics(t, cancel)
	assert.Empty(t, b.subs, "an emptied member entry is dropped")
}

func TestBroker_CancelIsIdempotentAndStopsDelivery(t *testing.T) {
	b := NewBroker()
	ch, cancel := sub(t, b, 1, 10)
	cancel()
	assert.NotPanics(t, cancel)

	b.Publish(1, 10, Event{Type: EventCreated})

	_, ok := <-ch
	assert.False(t, ok, "a cancelled channel is closed and gets nothing")
	assert.Empty(t, b.subs)
}

func TestBroker_PublishDoesNotBlockOnAStuckSubscriber(t *testing.T) {
	b := NewBroker()
	_, cancel := sub(t, b, 1, 10) // never read
	defer cancel()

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
				ch, cancel, err := b.Subscribe(1, 10)
				if err != nil {
					t.Errorf("subscribe: %v", err)
					return
				}
				select {
				case <-ch:
				default:
				}
				cancel()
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
	chans := make([]<-chan Event, 0, maxStreamsPerMember+1)
	cancels := make([]func(), 0, maxStreamsPerMember+1)
	for i := 0; i < maxStreamsPerMember+1; i++ {
		ch, cancel := sub(t, b, 1, 10)
		chans = append(chans, ch)
		cancels = append(cancels, cancel)
	}
	other, cancelOther := sub(t, b, 1, 11) // another member is unaffected
	defer cancelOther()

	select {
	case _, ok := <-chans[0]:
		assert.False(t, ok, "the oldest stream is closed")
	case <-time.After(waitFor):
		t.Fatal("timed out waiting for the oldest stream to close")
	}
	assert.Len(t, b.subs[key{orgID: 1, userID: 10}], maxStreamsPerMember)

	b.Publish(1, 10, Event{Type: EventCreated})
	for _, ch := range chans[1:] { // the other 15 and the new one
		assert.Equal(t, EventCreated, recv(t, ch).Type)
	}
	assertNothing(t, other)

	// The evicted stream's cancel is a no-op; the rest cancel cleanly.
	for _, cancel := range cancels {
		assert.NotPanics(t, cancel)
	}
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
				ch, cancel, err := b.Subscribe(1, 10)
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
				case <-ch:
				default:
				}
				cancel()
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
	a, cancelA := sub(t, b, 1, 10)
	c, cancelC := sub(t, b, 2, 20)

	b.Close()

	for _, ch := range []<-chan Event{a, c} {
		select {
		case _, ok := <-ch:
			assert.False(t, ok, "want the stream closed")
		case <-time.After(waitFor):
			t.Fatal("timed out waiting for Close to end a stream")
		}
	}
	assert.Empty(t, b.subs)

	_, _, err := b.Subscribe(1, 10)
	assert.ErrorIs(t, err, ErrClosed)
	assert.NotPanics(t, b.Close)
	assert.NotPanics(t, cancelA)
	assert.NotPanics(t, cancelC)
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
				_, cancel, err := b.Subscribe(1, 10)
				b.Publish(1, 10, Event{Type: EventCreated})
				if err == nil {
					cancel()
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
	_, _, err := b.Subscribe(1, 10)
	assert.ErrorIs(t, err, ErrClosed)
	assert.Empty(t, b.subs)
}
