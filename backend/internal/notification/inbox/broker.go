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

type subscriber struct {
	ch  chan Event
	seq uint64 // subscription order, to find a member's oldest stream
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

// Subscribe registers one stream, or refuses it with ErrClosed. The channel
// is closed if the stream falls behind, if it is the member's oldest when a
// stream past maxStreamsPerMember opens, or when the broker closes; cancel is
// idempotent and safe after that.
func (b *Broker) Subscribe(orgID, userID int) (<-chan Event, func(), error) {
	k := key{orgID: orgID, userID: userID}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, nil, ErrClosed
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
		// Remove, then close: the oldest stream's own cancel stays a no-op.
		delete(set, oldest)
		close(oldest.ch)
	}
	b.nextSeq++
	s := &subscriber{ch: make(chan Event, clientBuffer), seq: b.nextSeq}
	set[s] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			// Whoever removes the subscriber closes its channel. If Publish,
			// a newer Subscribe or Close already removed it, they closed it.
			if b.remove(k, s) {
				close(s.ch)
			}
		})
	}
	return s.ch, cancel, nil
}

// Publish never blocks. A subscriber whose buffer is full is removed and its
// channel closed: its client reconnects and refetches.
func (b *Broker) Publish(orgID, userID int, ev Event) {
	k := key{orgID: orgID, userID: userID}

	// The lock is held across the sends so removal and close cannot race a
	// concurrent cancel. Sends never block, so holding it stays cheap.
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs[k] {
		select {
		case s.ch <- ev:
		default:
			b.remove(k, s)
			close(s.ch)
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
			close(s.ch)
		}
		delete(b.subs, k)
	}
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
