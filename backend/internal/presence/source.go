package presence

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/geofence"
	"github.com/trakrf/platform/backend/internal/models/organization"
	"github.com/trakrf/platform/backend/internal/models/outputdevice"
)

// lookupTimeout bounds each tuning lookup. Arbitration resolves tuning inside
// the scan transaction, so a stalled lookup must not hold it open.
const lookupTimeout = 2 * time.Second

// sourceStore is the storage surface TuningSource needs; *storage.Storage satisfies it.
type sourceStore interface {
	GetOrganizationByID(ctx context.Context, id int) (*organization.Organization, error)
	ListOutputDevicesForLocation(ctx context.Context, orgID, locationID int) ([]outputdevice.OutputDevice, error)
	GetOrgGeofenceDefaults(ctx context.Context, orgID int) (organization.GeofenceDefaults, error)
}

// TuningSource reads the org and location tiers from the database, cached for a TTL:
// a tuning change reaches the layer within that long. A failed lookup keeps the
// last good value (or, with none, leaves the tier empty so the lower tiers
// apply), is logged, and is not retried until the TTL passes. It never fails a
// scan. Safe for concurrent use.
type TuningSource struct {
	store sourceStore
	ttl   time.Duration
	geo   geofence.Config
	log   zerolog.Logger
	now   func() time.Time

	mu   sync.Mutex
	orgs map[int]cached[Overrides]
	locs map[[2]int]cached[*time.Duration]
}

type cached[T any] struct {
	v       T
	expires time.Time
}

func NewTuningSource(store sourceStore, ttl time.Duration, log *zerolog.Logger) *TuningSource {
	return &TuningSource{
		store: store,
		ttl:   ttl,
		geo:   geofence.DefaultConfig(),
		log:   log.With().Str("component", "presence").Logger(),
		now:   time.Now,
		orgs:  map[int]cached[Overrides]{},
		locs:  map[[2]int]cached[*time.Duration]{},
	}
}

// Org returns the org tier: organizations.metadata.presence_defaults.
func (s *TuningSource) Org(ctx context.Context, orgID int) Overrides {
	return lookup(ctx, s, s.orgs, orgID, "org", func(ctx context.Context) (Overrides, error) {
		org, err := s.store.GetOrganizationByID(ctx, orgID)
		if err != nil || org == nil {
			return Overrides{}, err
		}
		return OverridesFromMetadata(org.Metadata), nil
	})
}

// LocationAgeOut returns the location tier: the longest resolved age-out of
// the presence-mode outputs bound to the location (geofence's own tiers), so
// the live map and the alarm agree on when someone left. Nil when the location
// has none; egress outputs have no notion of departure and do not count.
func (s *TuningSource) LocationAgeOut(ctx context.Context, orgID, locationID int) *time.Duration {
	return lookup(ctx, s, s.locs, [2]int{orgID, locationID}, "location", func(ctx context.Context) (*time.Duration, error) {
		devs, err := s.store.ListOutputDevicesForLocation(ctx, orgID, locationID)
		if err != nil || len(devs) == 0 {
			return nil, err
		}
		defaults, err := s.store.GetOrgGeofenceDefaults(ctx, orgID)
		if err != nil {
			return nil, err
		}
		var longest *time.Duration
		for _, d := range devs {
			t := geofence.Resolve(s.geo, defaults, d)
			if t.Mode != outputdevice.ModePresence || t.AgeOutSeconds <= 0 {
				continue
			}
			if age := time.Duration(t.AgeOutSeconds) * time.Second; longest == nil || age > *longest {
				longest = &age
			}
		}
		return longest, nil
	})
}

func lookup[K comparable, T any](ctx context.Context, s *TuningSource, cache map[K]cached[T], key K, tier string, load func(context.Context) (T, error)) T {
	now := s.now()
	s.mu.Lock()
	c, ok := cache[key]
	s.mu.Unlock()
	if ok && now.Before(c.expires) {
		return c.v
	}

	lctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	v, err := load(lctx)
	if err != nil {
		s.log.Warn().Err(err).Str("tier", tier).Interface("key", key).Msg("presence tuning lookup failed; keeping the last good value")
		metricTuningLookupErrors.WithLabelValues(tier).Inc()
		v = c.v // zero when nothing was cached
	}
	s.mu.Lock()
	cache[key] = cached[T]{v: v, expires: now.Add(s.ttl)}
	s.mu.Unlock()
	return v
}
