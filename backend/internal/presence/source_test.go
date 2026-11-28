package presence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"

	"github.com/trakrf/platform/backend/internal/models/organization"
	"github.com/trakrf/platform/backend/internal/models/outputdevice"
)

type fakeSourceStore struct {
	orgMeta  map[string]any
	devices  map[int][]outputdevice.OutputDevice // by location
	defaults organization.GeofenceDefaults
	err      error
	orgCalls int
	devCalls int
}

func (f *fakeSourceStore) GetOrganizationByID(_ context.Context, id int) (*organization.Organization, error) {
	f.orgCalls++
	if f.err != nil {
		return nil, f.err
	}
	return &organization.Organization{ID: id, Metadata: f.orgMeta}, nil
}

func (f *fakeSourceStore) ListOutputDevicesForLocation(_ context.Context, _, loc int) ([]outputdevice.OutputDevice, error) {
	f.devCalls++
	if f.err != nil {
		return nil, f.err
	}
	return f.devices[loc], nil
}

func (f *fakeSourceStore) GetOrgGeofenceDefaults(context.Context, int) (organization.GeofenceDefaults, error) {
	return f.defaults, f.err
}

func output(id int, md map[string]any) outputdevice.OutputDevice {
	return outputdevice.OutputDevice{ID: id, Metadata: md}
}

type manualNow struct{ t time.Time }

func (m *manualNow) now() time.Time { return m.t }

func newTestSource(store *fakeSourceStore) (*TuningSource, *manualNow) {
	clk := &manualNow{t: t0}
	log := zerolog.Nop()
	s := NewTuningSource(store, 30*time.Second, &log)
	s.now = clk.now
	return s, clk
}

func TestSource_LocationAgeOutIsTheLongestPresenceOutputThere(t *testing.T) {
	store := &fakeSourceStore{devices: map[int][]outputdevice.OutputDevice{
		1: {
			output(1, map[string]any{"mode": "presence", "age_out_seconds": float64(20)}),
			output(2, map[string]any{"mode": "presence", "age_out_seconds": float64(45)}),
			output(3, map[string]any{"mode": "egress", "age_out_seconds": float64(300), "auto_off_seconds": float64(5)}),
		},
		2: {output(4, map[string]any{"mode": "egress", "auto_off_seconds": float64(5)})},
	}}
	s, _ := newTestSource(store)

	got := s.LocationAgeOut(context.Background(), 7, 1)
	if assert.NotNil(t, got) {
		assert.Equal(t, 45*time.Second, *got, "egress outputs do not count")
	}
	assert.Nil(t, s.LocationAgeOut(context.Background(), 7, 2), "egress only: technology default applies")
	assert.Nil(t, s.LocationAgeOut(context.Background(), 7, 3), "no outputs")
}

func TestSource_PresenceOutputInheritsTheOrgAgeOut(t *testing.T) {
	age := 90
	store := &fakeSourceStore{
		devices:  map[int][]outputdevice.OutputDevice{1: {output(1, map[string]any{"mode": "presence"})}},
		defaults: organization.GeofenceDefaults{AgeOutSeconds: &age},
	}
	s, _ := newTestSource(store)
	got := s.LocationAgeOut(context.Background(), 7, 1)
	if assert.NotNil(t, got) {
		assert.Equal(t, 90*time.Second, *got, "geofence.Resolve: org tier under the output")
	}
}

func TestSource_CachesForTTL(t *testing.T) {
	store := &fakeSourceStore{orgMeta: map[string]any{"presence_defaults": map[string]any{"age_out_seconds": float64(75)}}}
	s, clk := newTestSource(store)
	ctx := context.Background()

	assert.Equal(t, Overrides{AgeOutSeconds: ip(75)}, s.Org(ctx, 7))
	s.Org(ctx, 7)
	s.LocationAgeOut(ctx, 7, 1)
	s.LocationAgeOut(ctx, 7, 1)
	assert.Equal(t, 1, store.orgCalls)
	assert.Equal(t, 1, store.devCalls)

	clk.t = clk.t.Add(31 * time.Second)
	s.Org(ctx, 7)
	s.LocationAgeOut(ctx, 7, 1)
	assert.Equal(t, 2, store.orgCalls)
	assert.Equal(t, 2, store.devCalls)
}

func TestSource_FailedLookupKeepsTheLastGoodValue(t *testing.T) {
	store := &fakeSourceStore{
		orgMeta: map[string]any{"presence_defaults": map[string]any{"offset_db": float64(3)}},
		devices: map[int][]outputdevice.OutputDevice{1: {output(1, map[string]any{"mode": "presence", "age_out_seconds": float64(20)})}},
	}
	s, clk := newTestSource(store)
	ctx := context.Background()
	s.Org(ctx, 7)
	s.LocationAgeOut(ctx, 7, 1)

	store.err = errors.New("db down")
	clk.t = clk.t.Add(time.Minute)
	assert.Equal(t, Overrides{OffsetDB: ip(3)}, s.Org(ctx, 7))
	if got := s.LocationAgeOut(ctx, 7, 1); assert.NotNil(t, got) {
		assert.Equal(t, 20*time.Second, *got)
	}
	assert.Equal(t, Overrides{}, s.Org(ctx, 8), "nothing cached: the lower tiers apply")
}
