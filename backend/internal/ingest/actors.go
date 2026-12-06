package ingest

import (
	"strconv"
	"time"

	"github.com/trakrf/platform/backend/internal/actor"
	"github.com/trakrf/platform/backend/internal/arbitration"
	"github.com/trakrf/platform/backend/internal/detection"
	"github.com/trakrf/platform/backend/internal/storage"
)

// defaultMailbox is how many messages each org's mailbox, and the fallback's,
// holds before the oldest is dropped. A message dropped from an org's mailbox
// was never audited, so it leaves no tag_scans row: only the drop counter.
const defaultMailbox = 1024

// message is one MQTT message as it arrived. receivedAt is stamped on arrival,
// so time spent queued never shifts the server time the reads are judged at.
type message struct {
	topic      string
	payload    []byte
	receivedAt time.Time
}

// job is a message routed to its org. tagScanID is 0 until its audit row is
// written: the org's actor writes it for a registry hit, the fallback for a miss.
type job struct {
	message
	route     storage.ScanRoute
	tagScanID int64
}

// Stages are the stateful stages of one org's pipeline. Each org's actor builds
// its own, so their in-memory state is that actor's alone (ADR 0028).
type Stages struct {
	Detector *detection.Pipeline // nil disables in-transaction detection
	Arbiter  *arbitration.Stage  // nil stores every read as observed
}

// orgPipeline is one org's actor and the stages only it touches.
type orgPipeline struct {
	*actor.Actor[job]
	stages Stages
}

func (s *Subscriber) capacity() int {
	if s.mailbox > 0 {
		return s.mailbox
	}
	return defaultMailbox
}

// org returns the org's pipeline, starting it on first use; nil once stopped.
func (s *Subscriber) org(id int) *orgPipeline {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	if p, ok := s.orgs[id]; ok {
		return p
	}
	if s.orgs == nil {
		s.orgs = map[int]*orgPipeline{}
	}
	p := &orgPipeline{}
	if s.newStages != nil {
		p.stages = s.newStages()
	}
	p.Actor = actor.New(s.capacity(), metricMailboxDropped.WithLabelValues("org", strconv.Itoa(id)).Inc,
		func(j job) { s.derive(p.stages, j) })
	s.orgs[id] = p
	return p
}

// fallbackActor returns the actor for topics the registry does not know,
// starting it on first use; nil once stopped.
func (s *Subscriber) fallbackActor() *actor.Actor[message] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	if s.fallback == nil {
		s.fallback = actor.New(s.capacity(), metricMailboxDropped.WithLabelValues("fallback", "").Inc, func(m message) {
			if j, ok := s.resolve(m); ok {
				s.enqueue(j)
			}
		})
	}
	return s.fallback
}

// enqueue hands a routed message to its org's actor. It never blocks.
func (s *Subscriber) enqueue(j job) {
	if p := s.org(j.route.OrgID); p != nil {
		p.Submit(j)
	}
}

// stopActors stops every actor, dropping what is queued. Idempotent.
func (s *Subscriber) stopActors() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	for _, p := range s.orgs {
		p.Stop()
	}
	if s.fallback != nil {
		s.fallback.Stop()
	}
}
