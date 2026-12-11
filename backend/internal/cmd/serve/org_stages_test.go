package serve

import (
	"reflect"
	"testing"
	"time"

	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/arbitration"
	"github.com/trakrf/platform/backend/internal/crossing"
	"github.com/trakrf/platform/backend/internal/detection"
	"github.com/trakrf/platform/backend/internal/geofence"
	"github.com/trakrf/platform/backend/internal/presence"
	"github.com/trakrf/platform/backend/internal/storage"
)

// reachable adds to seen every pointer reachable from v, with its type, skipping
// those in stop. Funcs are not followed.
func reachable(v reflect.Value, stop map[uintptr]reflect.Type, seen map[uintptr]reflect.Type) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Chan:
		if v.IsNil() {
			return
		}
		p := v.Pointer()
		if _, ok := stop[p]; ok {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = v.Type()
		switch v.Kind() {
		case reflect.Pointer:
			reachable(v.Elem(), stop, seen)
		case reflect.Map:
			for it := v.MapRange(); it.Next(); {
				reachable(it.Key(), stop, seen)
				reachable(it.Value(), stop, seen)
			}
		}
	case reflect.Interface:
		reachable(v.Elem(), stop, seen)
	case reflect.Struct:
		for i := range v.NumField() {
			reachable(v.Field(i), stop, seen)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			reachable(v.Index(i), stop, seen)
		}
	}
}

// Every org's actor calls newOrgStages, so anything it returns that the inputs
// did not hand in must be fresh per call: a tracker or an arbiter shared by two
// orgs would be raced by their actors (ADR 0028).
func TestNewOrgStages_SharesNothingButItsInputs(t *testing.T) {
	log := zerolog.Nop()
	store := &storage.Storage{}
	engine := geofence.NewEngine(geofence.Config{}, store, nil, &log)
	t.Cleanup(engine.Stop)
	d := orgStageDeps{
		log:            &log,
		geofence:       engine,
		store:          store,
		recorder:       detection.NewRecorder(store, nil),
		arbCfg:         arbitration.DefaultConfig(),
		presenceSystem: presence.System(time.Second, 6),
		presenceTuning: presence.NewTuningSource(store, time.Second, &log),
		crossingCfg:    crossing.DefaultConfig(),
	}

	shared := map[uintptr]reflect.Type{}
	reachable(reflect.ValueOf(d), nil, shared)
	reachable(reflect.ValueOf(zlog.Logger), nil, shared) // process-wide; the move stage logs through it

	a, b := map[uintptr]reflect.Type{}, map[uintptr]reflect.Type{}
	reachable(reflect.ValueOf(newOrgStages(d)), shared, a)
	reachable(reflect.ValueOf(newOrgStages(d)), shared, b)
	typesA := map[reflect.Type]bool{}
	for _, typ := range a {
		typesA[typ] = true
	}

	// The walk must reach the state that matters, or the check below proves nothing.
	for _, typ := range []reflect.Type{
		reflect.TypeFor[*crossing.Tracker](),
		reflect.TypeFor[*arbitration.Arbiter](),
		reflect.TypeFor[*detection.Pipeline](),
	} {
		require.True(t, typesA[typ], "the walk never reached a %v", typ)
	}
	for p, typ := range a {
		_, both := b[p]
		assert.False(t, both, "two calls share a %v the inputs did not hand in", typ)
	}
}
