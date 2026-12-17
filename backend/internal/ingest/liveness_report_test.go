package ingest

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/storage"
)

type reportRig struct {
	rep  *LivenessReporter
	tr   *liveness.Tracker
	cfg  Config
	now  time.Time
	gens map[int]uint64
	logs *bytes.Buffer
}

// newReportRig wires a reporter to a real tracker with a fake clock. The gauge
// is global, so cleanup syncs an empty list to remove every series.
func newReportRig(t *testing.T) *reportRig {
	t.Helper()
	g := &reportRig{
		cfg: Config{GatewayThreshold: time.Minute}, now: time.Unix(1000, 0),
		gens: map[int]uint64{}, logs: &bytes.Buffer{},
	}
	g.rep = NewLivenessReporter(zerolog.New(g.logs))
	g.tr = liveness.New(
		func() time.Time { return g.now },
		func(_ time.Duration, id int, gen uint64) { g.gens[id] = gen },
		g.rep.OnChange,
	)
	t.Cleanup(func() { g.rep.Sync(g.tr, nil, g.cfg) })
	return g
}

func (g *reportRig) sync(routes ...storage.ScanRoute) { g.rep.Sync(g.tr, routes, g.cfg) }

// silence moves the clock past the threshold and runs the device's expiry check.
func (g *reportRig) silence(id int) {
	g.now = g.now.Add(2 * time.Minute)
	g.tr.Expire(id, g.gens[id])
}

func route(orgID, id int, name, orgName string) storage.ScanRoute {
	return storage.ScanRoute{
		OrgID: orgID, ScanDeviceID: id, DeviceType: scandevice.DeviceTypeGLS10,
		IsActive: true, Name: name, OrgName: orgName,
	}
}

// series returns every device_silent series as "org_id|org_name|device_id|device_name|device_type" -> value.
func series(t *testing.T) map[string]float64 {
	t.Helper()
	fams, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, f := range fams {
		if f.GetName() != "device_silent" {
			continue
		}
		for _, m := range f.GetMetric() {
			v := map[string]string{}
			for _, l := range m.GetLabel() {
				v[l.GetName()] = l.GetValue()
			}
			k := strings.Join([]string{v["org_id"], v["org_name"], v["device_id"], v["device_name"], v["device_type"]}, "|")
			out[k] = m.GetGauge().GetValue()
		}
	}
	return out
}

func TestDeviceSilentMetric_ShowsInMetricsWithFiveLabels(t *testing.T) {
	g := newReportRig(t)
	g.sync(route(9001, 9101, "gw-a", "Acme"))

	scrape := func() string {
		rec := httptest.NewRecorder()
		promhttp.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
		return rec.Body.String()
	}
	const labels = `device_silent{device_id="9101",device_name="gw-a",device_type="gl_s10",org_id="9001",org_name="Acme"}`
	assert.Contains(t, scrape(), labels+" 0", "tracked, never changed")

	g.silence(9101)
	assert.Contains(t, scrape(), labels+" 1")

	g.tr.Heard(9101, g.now)
	assert.Contains(t, scrape(), labels+" 0")
}

func TestDeviceSilentMetric_UntrackedDeviceLosesSeries(t *testing.T) {
	g := newReportRig(t)
	g.sync(route(9001, 9101, "gw-a", "Acme"), route(9001, 9102, "gw-b", "Acme"))
	g.silence(9101)
	require.Equal(t, 1.0, series(t)["9001|Acme|9101|gw-a|gl_s10"])

	inactive := route(9001, 9101, "gw-a", "Acme")
	inactive.IsActive = false
	g.sync(inactive) // 9101 is inactive, 9102 is gone

	assert.NotContains(t, series(t), "9001|Acme|9101|gw-a|gl_s10")
	assert.NotContains(t, series(t), "9001|Acme|9102|gw-b|gl_s10")
}

func TestDeviceSilentMetric_RenameMovesSeriesAndKeepsState(t *testing.T) {
	cases := map[string]storage.ScanRoute{
		"device rename": route(9001, 9101, "gw-new", "Acme"),
		"org rename":    route(9001, 9101, "gw-a", "Acme Inc"),
	}
	for name, renamed := range cases {
		t.Run(name, func(t *testing.T) {
			g := newReportRig(t)
			g.sync(route(9001, 9101, "gw-a", "Acme"))
			g.silence(9101)

			g.sync(renamed)

			got := series(t)
			assert.NotContains(t, got, "9001|Acme|9101|gw-a|gl_s10")
			assert.Equal(t, map[string]float64{
				fmt.Sprintf("9001|%s|9101|%s|gl_s10", renamed.OrgName, renamed.Name): 1,
			}, got, "silent stays 1 across the rename")

			g.tr.Heard(9101, g.now)
			for _, v := range series(t) {
				assert.Equal(t, 0.0, v)
			}
		})
	}
}

func TestLivenessReporter_LogsEachChange(t *testing.T) {
	g := newReportRig(t)
	g.sync(route(9001, 9101, "gw-a", "Acme"))

	g.silence(9101)
	out := g.logs.String()
	assert.Equal(t, 1, strings.Count(out, "\n"))
	for _, want := range []string{`"level":"warn"`, `"message":"device silent"`, `"org_id":9001`, `"org_name":"Acme"`, `"device_id":9101`, `"device_name":"gw-a"`} {
		assert.Contains(t, out, want)
	}

	g.logs.Reset()
	g.tr.Heard(9101, g.now)
	out = g.logs.String()
	assert.Equal(t, 1, strings.Count(out, "\n"))
	assert.Contains(t, out, `"level":"info"`)
	assert.Contains(t, out, `"message":"device heard again"`)
}

func TestLivenessReporter_UnknownDeviceIgnored(t *testing.T) {
	g := newReportRig(t)
	require.NotPanics(t, func() {
		g.rep.OnChange(liveness.Event{Device: liveness.Device{ID: 9999, Name: "ghost"}, Silent: true})
	})
	assert.Empty(t, series(t))
	assert.Empty(t, g.logs.String())
}
