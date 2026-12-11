// Package actor runs one owner's work (an org's, ADR 0028) on one goroutine,
// fed by a bounded mailbox.
package actor

import "sync"

// Actor runs items on one goroutine. Items queue in a bounded mailbox that drops
// the oldest on overflow: reads are QoS 0, and buffering them produces phantom
// presence. Control work (ticks, snapshot requests) is never dropped and runs
// first.
type Actor[T any] struct {
	capacity int
	onDrop   func() // nil: drops are not counted
	process  func(T)

	mu      sync.Mutex
	items   []T
	ctl     []func()
	stopped bool
	wake    chan struct{}
	done    chan struct{}
}

// New starts an actor that hands each item to process. onDrop, when set, runs
// once for each item the mailbox drops.
func New[T any](capacity int, onDrop func(), process func(T)) *Actor[T] {
	a := &Actor[T]{capacity: capacity, onDrop: onDrop, process: process, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go a.run()
	return a
}

func (a *Actor[T]) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Submit queues an item and never blocks. It reports false once stopped.
func (a *Actor[T]) Submit(item T) bool {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return false
	}
	dropped := len(a.items) >= a.capacity
	if dropped {
		a.items = a.pop()
	}
	a.items = append(a.items, item)
	a.mu.Unlock()
	if dropped && a.onDrop != nil {
		a.onDrop()
	}
	a.signal()
	return true
}

// Control queues f to run on the actor. It reports false once stopped.
func (a *Actor[T]) Control(f func()) bool {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return false
	}
	a.ctl = append(a.ctl, f)
	a.mu.Unlock()
	a.signal()
	return true
}

// Queued is the number of items waiting.
func (a *Actor[T]) Queued() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.items)
}

// Done is closed once the actor has stopped.
func (a *Actor[T]) Done() <-chan struct{} { return a.done }

// Stop drops whatever is queued; the item in hand finishes. Idempotent.
func (a *Actor[T]) Stop() {
	a.mu.Lock()
	if !a.stopped {
		a.stopped = true
		a.items, a.ctl = nil, nil
		close(a.done)
	}
	a.mu.Unlock()
}

func (a *Actor[T]) next() (func(), *T, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.ctl) > 0 {
		f := a.ctl[0]
		a.ctl = a.ctl[1:]
		return f, nil, true
	}
	if len(a.items) > 0 {
		item := a.items[0]
		a.items = a.pop()
		return nil, &item, true
	}
	return nil, nil, false
}

// pop drops the head, clearing its slot so the backing array does not keep it
// alive until the next reallocation. Call with a.mu held.
func (a *Actor[T]) pop() []T {
	var zero T
	a.items[0] = zero
	return a.items[1:]
}

func (a *Actor[T]) run() {
	for {
		select {
		case <-a.done:
			return
		case <-a.wake:
		}
		for {
			f, item, ok := a.next()
			if !ok {
				break
			}
			if f != nil {
				f()
			} else {
				a.process(*item)
			}
		}
	}
}
