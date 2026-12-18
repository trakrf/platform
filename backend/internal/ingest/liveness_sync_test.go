package ingest

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/services/topicroute"
	"github.com/trakrf/platform/backend/internal/storage"
)

type syncLister struct {
	m      map[string]storage.ScanRoute
	listed chan struct{} // optional: told of each reconcile's read of the routes
}

func (l *syncLister) ListScanTopics(context.Context) (map[string]storage.ScanRoute, error) {
	m := l.m
	if l.listed != nil {
		select {
		case l.listed <- struct{}{}:
		default:
		}
	}
	return m, nil
}

// syncRig is a subscriber on a real registry, wired by TrackLiveness and
// resumed, as if the broker had connected.
type syncRig struct {
	lister *syncLister
	reg    *topicroute.Registry
	s      *Subscriber
	tr     *liveness.Tracker
}

// newSyncRig builds the registry from routes first, so the startup sync is
// what tracks them.
func newSyncRig(t *testing.T, cfg Config, routes map[string]storage.ScanRoute) *syncRig {
	t.Helper()
	g := &syncRig{lister: &syncLister{m: routes}}
	log := zerolog.New(io.Discard)
	g.reg = topicroute.NewRegistry(g.lister, log)
	require.NoError(t, g.reg.Reconcile(context.Background()))
	g.s = &Subscriber{cfg: cfg, registry: g.reg, log: log}
	g.tr = g.s.TrackLiveness(log)
	t.Cleanup(func() {
		g.s.Stop()
		g.reconcile(t, nil) // the gauge is global: remove every series
		g.reg.SetOnReconcile(nil)
	})
	return g
}

func (g *syncRig) reconcile(t *testing.T, routes map[string]storage.ScanRoute) {
	t.Helper()
	g.lister.m = routes
	require.NoError(t, g.reg.Reconcile(context.Background()))
}

// tracked reports whether the tracker knows the device: Heard stores a time
// only for a tracked device, and only while the tracker runs.
func (g *syncRig) tracked(id int) bool {
	g.tr.Resume(time.Now())
	g.tr.Heard(id, time.Now())
	heard, _ := g.tr.Snapshot(id)
	return !heard.IsZero()
}

var syncCfg = Config{GatewayThreshold: 5 * time.Minute, ReaderThreshold: 90 * time.Second}

func gwRoute(id int, name string, active bool) storage.ScanRoute {
	return storage.ScanRoute{OrgID: 7, OrgName: "Acme", ScanDeviceID: id, Name: name, IsActive: active, DeviceType: scandevice.DeviceTypeGLS10}
}

func TestTrackLiveness_StartsPausedAndSyncsOnce(t *testing.T) {
	g := newSyncRig(t, syncCfg, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "dock", true)})

	g.tr.Heard(1, time.Now())
	heard, _ := g.tr.Snapshot(1)
	assert.True(t, heard.IsZero(), "paused: a message is ignored until the broker connects")

	assert.True(t, g.tracked(1), "tracked from the startup sync, with no reconcile since")
}

func TestTrackLiveness_AttachesTheTrackerToTheSubscriber(t *testing.T) {
	g := newSyncRig(t, syncCfg, nil)

	assert.Same(t, g.tr, g.s.liveness)
}

func TestTrackLiveness_DeviceEditChangesTrackedSet(t *testing.T) {
	g := newSyncRig(t, syncCfg, nil)
	const dock = "7|1|gl_s10|Acme|dock"
	const gate = "7|1|gl_s10|Acme|gate"

	g.reconcile(t, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "dock", true)})
	assert.True(t, g.tracked(1))
	assert.False(t, g.tracked(2))
	assert.Contains(t, infoSeries(t), dock)

	// Rename: still tracked, and the info series has the new name.
	g.reconcile(t, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "gate", true)})
	assert.True(t, g.tracked(1))
	assert.Contains(t, infoSeries(t), gate)
	assert.NotContains(t, infoSeries(t), dock)

	// Add a second device.
	g.reconcile(t, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "gate", true), "b/reads": gwRoute(2, "yard", true)})
	assert.True(t, g.tracked(1))
	assert.True(t, g.tracked(2))

	// Set one inactive, remove the other.
	g.reconcile(t, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "gate", false)})
	assert.False(t, g.tracked(1))
	assert.False(t, g.tracked(2))

	// Active again.
	g.reconcile(t, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "gate", true)})
	assert.True(t, g.tracked(1))
	assert.Contains(t, silentSeries(t), "7|1|gl_s10", "its series is back before its first event")
	assert.Contains(t, infoSeries(t), gate)
}

func TestTrackLiveness_InactiveDeviceNotTracked(t *testing.T) {
	g := newSyncRig(t, syncCfg, nil)
	g.reconcile(t, map[string]storage.ScanRoute{"a/reads": gwRoute(1, "dock", false)})
	assert.False(t, g.tracked(1))
}

func TestTrackLiveness_ReaderNeedsFirstHeartbeat(t *testing.T) {
	g := newSyncRig(t, syncCfg, nil)
	r := storage.ScanRoute{OrgID: 7, ScanDeviceID: 3, IsActive: true, DeviceType: scandevice.DeviceTypeCS463}

	g.reconcile(t, map[string]storage.ScanRoute{"r/reads": r})
	assert.False(t, g.tracked(3))

	first := time.Now()
	r.FirstHeartbeatAt = &first
	g.reconcile(t, map[string]storage.ScanRoute{"r/reads": r})
	assert.True(t, g.tracked(3))
}
