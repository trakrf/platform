// Package inbox carries a member's in-app notification events to their open
// streams. In process only: correct while the backend runs as one replica.
// Scaling out needs a shared fan-out (e.g. Postgres LISTEN/NOTIFY) here.
package inbox

import (
	"errors"
	"sync"
)

// Named SSE events sent on a member's inbox stream.
const (
	EventCreated = "notification.created"
	EventViewed  = "notification.viewed"

	// EventEvicted is the last frame of a stream closed because the member
	// opened more than maxStreamsPerMember streams and this was the oldest.
	// Client contract: on stream.evicted, do not reconnect automatically;
	// fall back to the 15 s poll and reconnect only when the tab becomes
	// visible again (visibilitychange). Reconnecting at once would evict the
	// next-oldest stream, and a member with that many live tabs would churn
	// forever. On any other close, reconnect with backoff.
	EventEvicted = "stream.evicted"
)

// clientBuffer is how many events one stream may fall behind before it is
// dropped. A dropped client reconnects and refetches, so nothing is lost.
const clientBuffer = 16

// maxStreamsPerMember bounds one member's open streams in one org, so a client
// cannot make every Publish walk an unbounded list under the broker's lock.
// Opening one more closes the member's oldest stream: most likely a half-open
// connection (a sleeping laptop, a changed network) that would otherwise hold
// its place until its deadline.
const maxStreamsPerMember = 16

// ErrClosed refuses a stream once the broker is closed for shutdown.
var ErrClosed = errors.New("notification broker closed")

// Event is one SSE frame: Type is the event name, Data the JSON payload.
type Event struct {
	Type string
	Data []byte
}

type key struct{ orgID, userID int }

// CloseReason says why a subscription's channel closed.
type CloseReason string

const (
	// CloseNone: the channel is still open.
	CloseNone CloseReason = ""
	// CloseCancelled: the subscriber cancelled it.
	CloseCancelled CloseReason = "cancelled"
	// CloseOverflow: the subscriber fell clientBuffer events behind.
	CloseOverflow CloseReason = "overflow"
	// CloseEvicted: the member opened one stream more than
	// maxStreamsPerMember and this was their oldest.
	CloseEvicted CloseReason = "evicted"
	// CloseShutdown: the broker closed.
	CloseShutdown CloseReason = "shutdown"
)

type subscriber struct {
	ch     chan Event
	seq    uint64      // subscription order, to find a member's oldest stream
	reason CloseReason // set under the broker lock, before ch is closed
}

// Subscription is one open stream. C closes if the stream falls behind, if it
// is the member's oldest when a stream past maxStreamsPerMember opens, or when
// the broker closes; Reason then says which.
type Subscription struct {
	C <-chan Event

	b    *Broker
	k    key
	s    *subscriber
	once sync.Once
}

// Reason is why C closed, or CloseNone while it is open.
func (sub *Subscription) Reason() CloseReason {
	sub.b.mu.Lock()
	defer sub.b.mu.Unlock()
	return sub.s.reason
}

// Cancel ends the subscription. Idempotent, and safe after C has closed.
func (sub *Subscription) Cancel() {
	sub.once.Do(func() {
		sub.b.mu.Lock()
		defer sub.b.mu.Unlock()
		// Whoever removes the subscriber closes its channel. If Publish, a
		// newer Subscribe or Close already removed it, they closed it.
		if sub.b.remove(sub.k, sub.s) {
			end(sub.s, CloseCancelled)
		}
	})
}

// Broker fans events out to the open streams of one member in one org.
type Broker struct {
	mu      sync.Mutex
	subs    map[key]map[*subscriber]struct{}
	nextSeq uint64
	closed  bool
}

// NewBroker returns an empty broker.
func NewBroker() *Broker {
	return &Broker{subs: make(map[key]map[*subscriber]struct{})}
}

// Subscribe registers one stream, or refuses it with ErrClosed.
func (b *Broker) Subscribe(orgID, userID int) (*Subscription, error) {
	k := key{orgID: orgID, userID: userID}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrClosed
	}
	set, ok := b.subs[k]
	if !ok {
		set = make(map[*subscriber]struct{})
		b.subs[k] = set
	}
	if len(set) >= maxStreamsPerMember {
		var oldest *subscriber
		for o := range set {
			if oldest == nil || o.seq < oldest.seq {
				oldest = o
			}
		}
		// Remove, then close: the oldest stream's own Cancel stays a no-op.
		delete(set, oldest)
		end(oldest, CloseEvicted)
	}
	b.nextSeq++
	s := &subscriber{ch: make(chan Event, clientBuffer), seq: b.nextSeq}
	set[s] = struct{}{}
	return &Subscription{C: s.ch, b: b, k: k, s: s}, nil
}

// Publish never blocks. A subscriber whose buffer is full is removed and its
// channel closed: its client reconnects and refetches.
func (b *Broker) Publish(orgID, userID int, ev Event) {
	k := key{orgID: orgID, userID: userID}

	// The lock is held across the sends so removal and close cannot race a
	// concurrent Cancel. Sends never block, so holding it stays cheap.
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs[k] {
		select {
		case s.ch <- ev:
		default:
			b.remove(k, s)
			end(s, CloseOverflow)
		}
	}
}

// Close ends every open stream and refuses new ones, so a graceful shutdown
// is not held open by streams that would otherwise last until token expiry.
// Idempotent.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for k, set := range b.subs {
		for s := range set {
			end(s, CloseShutdown)
		}
		delete(b.subs, k)
	}
}

// end records why s closes, then closes it. Callers hold b.mu and have just
// removed s from the registry, so it runs once per subscriber.
func end(s *subscriber, reason CloseReason) {
	s.reason = reason
	close(s.ch)
}

// remove deletes s from the registry and drops an emptied member entry. It
// reports whether s was still registered. Callers hold b.mu.
func (b *Broker) remove(k key, s *subscriber) bool {
	set, ok := b.subs[k]
	if !ok {
		return false
	}
	if _, ok := set[s]; !ok {
		return false
	}
	delete(set, s)
	if len(set) == 0 {
		delete(b.subs, k)
	}
	return true
}
