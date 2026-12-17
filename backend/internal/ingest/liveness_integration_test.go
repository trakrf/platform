//go:build integration
// +build integration

package ingest

import (
	"context"
	"fmt"
	"math/rand"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/services/topicroute"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// brokerURLEnv names an MQTT broker that allows anonymous access, such as
// `docker run --rm -p 18830:1883 eclipse-mosquitto:2 mosquitto -c /mosquitto-no-auth.conf`
// with brokerURLEnv=tcp://localhost:18830.
const brokerURLEnv = "TRAKRF_TEST_MQTT_URL"

const livenessThreshold = 2 * time.Second

// mutableRoutes is the registry's store, and a test edits it between reconciles.
type mutableRoutes struct {
	mu sync.Mutex
	m  map[string]storage.ScanRoute
}

func (r *mutableRoutes) ListScanTopics(context.Context) (map[string]storage.ScanRoute, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]storage.ScanRoute, len(r.m))
	for k, v := range r.m {
		out[k] = v
	}
	return out, nil
}

func (r *mutableRoutes) set(topic string, rt storage.ScanRoute) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[topic] = rt
}

// livenessRig is the subscriber wired by TrackLiveness against a real broker.
// device is the one gateway the test follows. wireLivenessRig leaves the
// subscriber stopped; startLivenessRig connects it.
type livenessRig struct {
	reg     *topicroute.Registry
	routes  *mutableRoutes
	tracker *liveness.Tracker
	sub     *Subscriber
	pub     mqtt.Client
	topic   string
	device  storage.ScanRoute
	started time.Time
}

func wireLivenessRig(t *testing.T) *livenessRig {
	t.Helper()
	url := os.Getenv(brokerURLEnv)
	if url == "" {
		if testutil.AllowDBSkip() {
			t.Skipf("%s is unset; skipping because %s=1", brokerURLEnv, testutil.AllowDBSkipEnv)
		}
		t.Fatalf("%s is unset. Start a broker (see the comment on brokerURLEnv), or set %s=1 to skip.",
			brokerURLEnv, testutil.AllowDBSkipEnv)
	}

	// Unique ids and names keep these series apart from any other test's on the
	// default registry.
	n := rand.Intn(1_000_000_000) + 1_000_000
	r := &livenessRig{
		topic: fmt.Sprintf("liveness-test/%d/reads", n),
		device: storage.ScanRoute{
			OrgID: n, ScanDeviceID: n, DeviceType: scandevice.DeviceTypeGLS10,
			IsActive: true, Name: fmt.Sprintf("gw-%d", n), OrgName: fmt.Sprintf("org-%d", n),
		},
	}
	r.routes = &mutableRoutes{m: map[string]storage.ScanRoute{r.topic: r.device}}
	log := zerolog.Nop()
	cfg := Config{
		URL: url, ClientID: fmt.Sprintf("liveness-test-%d", n),
		GatewayThreshold: livenessThreshold, ReaderThreshold: livenessThreshold,
	}

	r.reg = topicroute.NewRegistry(r.routes, log)
	require.NoError(t, r.reg.Reconcile(context.Background()))

	r.sub = &Subscriber{cfg: cfg, store: &fakeScanStore{deviceType: scandevice.DeviceTypeGLS10}, registry: r.reg, log: log}
	r.reg.SetManager(r.sub)
	r.tracker = r.sub.TrackLiveness(log)
	t.Cleanup(func() {
		r.sub.Stop()
		r.reg.SetOnReconcile(nil)
		// Drop the series this test made; the reporter only removes them on a sync.
		metricDeviceSilent.DeleteLabelValues(r.labels(r.device)...)
	})

	opts := mqtt.NewClientOptions().AddBroker(url).SetClientID(fmt.Sprintf("liveness-test-pub-%d", n))
	r.pub = mqtt.NewClient(opts)
	tok := r.pub.Connect()
	require.True(t, tok.WaitTimeout(5*time.Second), "publisher connect timed out")
	require.NoError(t, tok.Error())
	t.Cleanup(func() { r.pub.Disconnect(100) })
	return r
}

func (r *livenessRig) start(t *testing.T) {
	t.Helper()
	r.started = time.Now()
	require.NoError(t, r.sub.Start())
}

func startLivenessRig(t *testing.T) *livenessRig {
	t.Helper()
	r := wireLivenessRig(t)
	r.start(t)
	return r
}

func (r *livenessRig) labels(d storage.ScanRoute) []string {
	return []string{strconv.Itoa(d.OrgID), d.OrgName, strconv.Itoa(d.ScanDeviceID), d.Name, d.DeviceType}
}

// send plays the device: one gateway message on its topic.
func (r *livenessRig) send(t *testing.T, payload []byte) {
	t.Helper()
	tok := r.pub.Publish(r.topic, 1, false, payload)
	require.True(t, tok.WaitTimeout(5*time.Second), "publish timed out")
	require.NoError(t, tok.Error())
}

// silent reads device_silent the way an operator does, from the /metrics text.
// ok is false when the device has no series.
func (r *livenessRig) silent() (v float64, ok bool) {
	rec := httptest.NewRecorder()
	promhttp.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	want := fmt.Sprintf(`device_name=%q`, r.device.Name)
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, "device_silent{") && strings.Contains(line, want) {
			f, err := strconv.ParseFloat(line[strings.LastIndex(line, " ")+1:], 64)
			if err != nil {
				return 0, false
			}
			return f, true
		}
	}
	return 0, false
}

func (r *livenessRig) wantSilent(t *testing.T, want float64, within time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		v, ok := r.silent()
		return ok && v == want
	}, within, 50*time.Millisecond, "device_silent should reach %v", want)
}

// heardOnce sends until the tracker has the device's first message, which
// shows the broker subscription is live.
func (r *livenessRig) heardOnce(t *testing.T, payload []byte) {
	t.Helper()
	require.Eventually(t, func() bool {
		r.send(t, payload)
		last, _ := r.tracker.Snapshot(r.device.ScanDeviceID)
		return !last.IsZero()
	}, 10*time.Second, 100*time.Millisecond, "the subscriber never heard the device")
}

func gatewayPayload(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../testutil/fixtures/gls10_read.json")
	require.NoError(t, err)
	return b
}

func TestLivenessIntegration_AStoppedDeviceGoesSilentAndComesBack(t *testing.T) {
	r := startLivenessRig(t)
	payload := gatewayPayload(t)
	r.heardOnce(t, payload)

	// Sending inside the threshold for longer than one threshold keeps it at 0.
	end := time.Now().Add(livenessThreshold + time.Second)
	for time.Now().Before(end) {
		r.send(t, payload)
		v, ok := r.silent()
		require.True(t, ok)
		require.Equal(t, 0.0, v, "a device that keeps sending is not silent")
		time.Sleep(400 * time.Millisecond)
	}

	stopped := time.Now()
	r.wantSilent(t, 1, livenessThreshold+3*time.Second)
	assert.GreaterOrEqual(t, time.Since(stopped), livenessThreshold-500*time.Millisecond, "silent only after about one threshold")

	r.send(t, payload)
	r.wantSilent(t, 0, 3*time.Second)
}

func TestLivenessIntegration_AnInactiveDeviceLosesItsSeries(t *testing.T) {
	r := startLivenessRig(t)
	r.heardOnce(t, gatewayPayload(t))
	r.wantSilent(t, 0, 3*time.Second)

	inactive := r.device
	inactive.IsActive = false
	r.routes.set(r.topic, inactive)
	require.NoError(t, r.reg.Reconcile(context.Background()))

	_, ok := r.silent()
	assert.False(t, ok, "the series is removed after the reconcile")
}

func TestLivenessIntegration_ADeadDeviceAtStartGoesSilent(t *testing.T) {
	r := wireLivenessRig(t) // the device never sends

	v, ok := r.silent()
	require.True(t, ok)
	require.Equal(t, 0.0, v, "tracked and not yet silent")

	// No broker connection for longer than one threshold: the count has not begun.
	require.Never(t, func() bool {
		v, _ := r.silent()
		return v != 0
	}, livenessThreshold+time.Second, 50*time.Millisecond, "silent before the broker connected")

	r.start(t)
	require.Never(t, func() bool {
		v, _ := r.silent()
		return v != 0
	}, livenessThreshold/2, 50*time.Millisecond, "one threshold counts from the broker connect")

	r.wantSilent(t, 1, livenessThreshold+5*time.Second)
	assert.GreaterOrEqual(t, time.Since(r.started), livenessThreshold, "silent only about one threshold after the connect")
}
