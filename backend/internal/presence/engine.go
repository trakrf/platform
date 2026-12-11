package presence

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/actor"
)

// ErrStopped is returned by Snapshot once the engine has stopped.
var ErrStopped = errors.New("presence engine stopped")

// tuner is the org and location tiers; *TuningSource satisfies it.
type tuner interface {
	Org(ctx context.Context, orgID int) Overrides
	LocationAgeOut(ctx context.Context, orgID, locationID int) *time.Duration
}

// StoredLocation is an asset's last stored location.
type StoredLocation struct {
	AssetID, LocationID int
	At                  time.Time
}

// StoredSource lists an org's stored locations, for the snapshot's fallback.
type StoredSource interface {
	StoredLocations(ctx context.Context, orgID int) ([]StoredLocation, error)
}

// EngineConfig configures the live tier.
type EngineConfig struct {
	System  Tuning // the system tier
	Mailbox int    // observations each org's mailbox holds; 0 means 1024
	Clock   Clock  // nil means RealClock
}

// tuneTimeout bounds the tuning lookups for one observation.
const tuneTimeout = 5 * time.Second

// Engine is the live tier of the presence layer: per org, the heard and
// live-room machines, run by that org's actor (ADR 0028). Observe is called
// after a scan commits and never blocks; records go to the Feed.
type Engine struct {
	cfg    EngineConfig
	tuner  tuner
	stored StoredSource
	feed   *Feed
	log    zerolog.Logger

	mu      sync.Mutex
	actors  map[int]*orgActor
	stopped bool
}

func NewEngine(cfg EngineConfig, t tuner, stored StoredSource, feed *Feed, log *zerolog.Logger) *Engine {
	if cfg.Mailbox <= 0 {
		cfg.Mailbox = 1024
	}
	if cfg.Clock == nil {
		cfg.Clock = RealClock{}
	}
	return &Engine{
		cfg: cfg, tuner: t, stored: stored, feed: feed,
		log:    log.With().Str("component", "presence").Logger(),
		actors: map[int]*orgActor{},
	}
}

// Feed is the engine's change feed.
func (e *Engine) Feed() *Feed { return e.feed }

// orgActor is an org's actor and the state only it touches.
type orgActor struct {
	*actor.Actor[Observation]
	st *orgState
}

// actor returns the org's actor, starting it on first use; nil once stopped.
func (e *Engine) actor(org int) *orgActor {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return nil
	}
	if a, ok := e.actors[org]; ok {
		return a
	}
	oa := &orgActor{}
	oa.st = newOrgState(org, func(d time.Duration, asset, loc int, gen uint64) {
		e.cfg.Clock.AfterFunc(d, func() {
			oa.Control(func() {
				e.publish(oa.st.expire(asset, loc, gen, e.cfg.Clock.Now()))
			})
		})
	})
	oa.Actor = actor.New(e.cfg.Mailbox, metricMailboxDropped.Inc, func(o Observation) { e.process(oa.st, o) })
	e.actors[org] = oa
	metricActors.Set(float64(len(e.actors)))
	return oa
}

// Observe hands a committed scan to its org's actor. It never blocks.
func (e *Engine) Observe(o Observation) {
	if a := e.actor(o.OrgID); a != nil {
		a.Submit(o)
	}
}

func (e *Engine) process(st *orgState, o Observation) {
	ctx, cancel := context.WithTimeout(context.Background(), tuneTimeout)
	defer cancel()
	tech := Technology(o.DeviceType)
	org := e.tuner.Org(ctx, o.OrgID)
	e.publish(st.observe(o, func(r ObservedRead) Tuning {
		return Resolve(e.cfg.System, tech, org, e.tuner.LocationAgeOut(ctx, o.OrgID, *r.LocationID), r.ScanPoint)
	}))
}

func (e *Engine) publish(recs []Record) {
	for _, r := range recs {
		metricRecords.WithLabelValues(string(r.Kind)).Inc()
		e.feed.Publish(r)
	}
}

// Snapshot returns a record for every asset of the org: the live record for an
// asset heard since the engine started, and its stored room (source stored,
// confidence 0) for one that has not been, so a first frame is never empty.
func (e *Engine) Snapshot(ctx context.Context, org int) ([]Record, error) {
	stored, err := e.stored.StoredLocations(ctx, org)
	if err != nil {
		return nil, fmt.Errorf("presence snapshot: stored locations: %w", err)
	}
	a := e.actor(org)
	if a == nil {
		return nil, ErrStopped
	}
	reply := make(chan []Record, 1)
	if !a.Control(func() { reply <- a.st.snapshot() }) {
		return nil, ErrStopped
	}
	var live []Record
	select {
	case live = <-reply:
	case <-a.Done():
		return nil, ErrStopped
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return mergeStored(org, live, stored), nil
}

// mergeStored adds a stored-room record for each asset with no live record and
// fills in a live record's stored room where the engine has not learnt it yet.
func mergeStored(org int, live []Record, stored []StoredLocation) []Record {
	byAsset := make(map[int]StoredLocation, len(stored))
	for _, s := range stored {
		byAsset[s.AssetID] = s
	}
	out := make([]Record, 0, len(live)+len(stored))
	seen := make(map[int]bool, len(live))
	for _, r := range live {
		seen[r.AssetID] = true
		if s, ok := byAsset[r.AssetID]; ok && r.StoredLocationID == nil {
			loc := s.LocationID
			r.StoredLocationID = &loc
		}
		out = append(out, r)
	}
	for _, s := range stored {
		if seen[s.AssetID] {
			continue
		}
		loc := s.LocationID
		out = append(out, Record{
			Kind: KindPosition, OrgID: org, AssetID: s.AssetID, ObservedAt: s.At,
			Source: SourceStored, LocationID: loc, StoredLocationID: &loc,
		})
	}
	return out
}

// Stop stops every org's actor, dropping what is queued. Idempotent.
func (e *Engine) Stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped = true
	for _, a := range e.actors {
		a.Stop()
	}
}
