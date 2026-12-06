package presence

import "sync"

// actor runs one org's work on one goroutine (ADR 0028). Observations queue in
// a bounded mailbox that drops the oldest on overflow: reads are QoS 0, and
// buffering them produces phantom presence. Control work (age-out ticks,
// snapshot requests) is never dropped and runs first.
type actor struct {
	capacity int
	process  func(Observation)

	mu      sync.Mutex
	obs     []Observation
	ctl     []func()
	stopped bool
	wake    chan struct{}
	done    chan struct{}
}

func newActor(capacity int, process func(Observation)) *actor {
	a := &actor{capacity: capacity, process: process, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go a.run()
	return a
}

func (a *actor) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// submit queues an observation and never blocks. It reports false once stopped.
func (a *actor) submit(o Observation) bool {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return false
	}
	if len(a.obs) >= a.capacity {
		a.obs = a.obs[1:]
		metricMailboxDropped.Inc()
	}
	a.obs = append(a.obs, o)
	a.mu.Unlock()
	a.signal()
	return true
}

// control queues f to run on the actor. It reports false once stopped.
func (a *actor) control(f func()) bool {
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

// queued is the number of observations waiting.
func (a *actor) queued() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.obs)
}

// stop drops whatever is queued; the observation in hand finishes.
func (a *actor) stop() {
	a.mu.Lock()
	if !a.stopped {
		a.stopped = true
		a.obs, a.ctl = nil, nil
		close(a.done)
	}
	a.mu.Unlock()
}

func (a *actor) next() (func(), *Observation, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.ctl) > 0 {
		f := a.ctl[0]
		a.ctl = a.ctl[1:]
		return f, nil, true
	}
	if len(a.obs) > 0 {
		o := a.obs[0]
		a.obs = a.obs[1:]
		return nil, &o, true
	}
	return nil, nil, false
}

func (a *actor) run() {
	for {
		select {
		case <-a.done:
			return
		case <-a.wake:
		}
		for {
			f, o, ok := a.next()
			if !ok {
				break
			}
			if f != nil {
				f()
			} else {
				a.process(*o)
			}
		}
	}
}
