package errtrack

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClock is a settable clock for the repeat limiter.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

// newTestHub returns a hub with its own client and a transport that records
// events, filtered by a limiter on the given clock.
func newTestHub(t *testing.T, clock *fakeClock) (*sentry.Hub, *sentry.MockTransport) {
	t.Helper()
	transport := &sentry.MockTransport{}
	limiter := NewLimiter(10*time.Minute, clock.now)
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:              "https://public@example.invalid/1",
		Transport:        transport,
		AttachStacktrace: true,
		BeforeSend:       limiter.BeforeSend,
	})
	require.NoError(t, err)
	return sentry.NewHub(client, sentry.NewScope()), transport
}

func TestLimiter_DropsRepeatsWithinWindow(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	l := NewLimiter(10*time.Minute, clock.now)

	assert.True(t, l.Allow("a"), "first sighting is sent")
	assert.False(t, l.Allow("a"), "repeat inside the window is dropped")
	assert.True(t, l.Allow("b"), "another key has its own budget")

	clock.t = clock.t.Add(10*time.Minute + time.Second)
	assert.True(t, l.Allow("a"), "the key is sent again once the window has passed")
}

func TestLimiter_PrunesOldKeys(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	l := NewLimiter(time.Minute, clock.now)
	for i := 0; i < maxKeys; i++ {
		l.Allow(string(rune('a'+i%26)) + time.Duration(i).String())
	}
	clock.t = clock.t.Add(2 * time.Minute)
	l.Allow("fresh")
	assert.LessOrEqual(t, len(l.last), 1, "expired keys are pruned once the map is full")
}

func TestLimiter_DropsNewKeysWhileFullOfLiveKeys(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	l := NewLimiter(time.Minute, clock.now)
	for i := 0; i < maxKeys; i++ {
		require.True(t, l.Allow(fmt.Sprintf("key-%d", i)))
	}

	assert.False(t, l.Allow("one-too-many"), "a full map of live keys drops the event")
	assert.Len(t, l.last, maxKeys, "the map does not grow past its bound")
}

func TestCapturePanic_SendsOncePerSiteAndValue(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	hub, transport := newTestHub(t, clock)
	ctx := sentry.SetHubOnContext(context.Background(), hub)

	for i := 0; i < 3; i++ {
		func() {
			defer func() { CapturePanic(ctx, "ingest.subscriber", recover(), map[string]string{"topic": "t/1"}) }()
			panic("bad payload")
		}()
	}
	func() {
		defer func() { CapturePanic(ctx, "ingest.subscriber", recover(), nil) }()
		panic(errors.New("other failure"))
	}()

	events := transport.Events()
	require.Len(t, events, 2, "a repeated panic is sent once; a different one is sent too")
	assert.Equal(t, "ingest.subscriber", events[0].Tags["site"])
	assert.Equal(t, "t/1", events[0].Tags["topic"])
	assert.Equal(t, sentry.LevelFatal, events[0].Level)
	assert.Contains(t, events[0].Message, "bad payload")
	require.NotEmpty(t, events[1].Exception)
	assert.Equal(t, "other failure", events[1].Exception[0].Value)
}

func TestCapturePanic_SameValueFromDifferentPlacesIsSentForEach(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	hub, transport := newTestHub(t, clock)
	ctx := sentry.SetHubOnContext(context.Background(), hub)

	var nilMap map[string]*int
	derefA := func() int { return *nilMap["a"] }
	derefB := func() int { return *nilMap["b"] }
	for _, f := range []func() int{derefA, derefB, derefA} {
		func() {
			defer func() { CapturePanic(ctx, "ingest.message", recover(), nil) }()
			f()
		}()
	}

	assert.Len(t, transport.Events(), 2, "two nil dereferences in different places are two events; the repeat is dropped")
}

func TestEventKey_SameErrorAtDifferentFramesDiffers(t *testing.T) {
	ev := func(fn string, line int) *sentry.Event {
		return &sentry.Event{Exception: []sentry.Exception{{
			Type:  "runtime.errorString",
			Value: "runtime error: invalid memory address or nil pointer dereference",
			Stacktrace: &sentry.Stacktrace{Frames: []sentry.Frame{
				{Module: "net/http", Function: "HandlerFunc.ServeHTTP", Lineno: 2200},
				{Module: "example/handlers", Function: fn, Lineno: line},
			}},
		}}}
	}
	assert.NotEqual(t, eventKey(ev("ListAssets", 40)), eventKey(ev("GetOrg", 12)))
	assert.Equal(t, eventKey(ev("ListAssets", 40)), eventKey(ev("ListAssets", 40)))
}

func TestBeforeSend_KeepsOnlyAllowlistedHeaders(t *testing.T) {
	l := NewLimiter(time.Minute, time.Now)
	ev := &sentry.Event{Message: "m", Request: &sentry.Request{Headers: map[string]string{
		"User-Agent":       "curl/8",
		"Content-Type":     "application/json",
		"Host":             "app.trakrf.id",
		"Cf-Connecting-Ip": "203.0.113.9",
		"X-Request-Id":     "abc",
	}}}

	out := l.BeforeSend(ev, nil)

	require.NotNil(t, out)
	assert.Equal(t, map[string]string{
		"User-Agent":   "curl/8",
		"Content-Type": "application/json",
		"Host":         "app.trakrf.id",
	}, out.Request.Headers)
}

func TestCapturePanic_NilIsNoop(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	hub, transport := newTestHub(t, clock)
	CapturePanic(sentry.SetHubOnContext(context.Background(), hub), "x", nil, nil)
	assert.Empty(t, transport.Events())
}

func TestCapturePanic_WithoutClientIsNoop(t *testing.T) {
	// No hub on the context and no global client: must not panic.
	assert.NotPanics(t, func() { CapturePanic(context.Background(), "x", "boom", nil) })
}

func TestCaptureServerError_KeyedByRoutePattern(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	hub, transport := newTestHub(t, clock)

	r := chi.NewRouter()
	r.Get("/api/v1/assets/{id}", func(w http.ResponseWriter, req *http.Request) {
		CaptureServerError(req, http.StatusInternalServerError, "internal_error", "req-"+chi.URLParam(req, "id"))
		w.WriteHeader(http.StatusInternalServerError)
	})

	for _, id := range []string{"1", "2", "3"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+id, nil)
		req = req.WithContext(sentry.SetHubOnContext(req.Context(), hub))
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	events := transport.Events()
	require.Len(t, events, 1, "the same route and error type is sent once per window")
	assert.Equal(t, sentry.LevelError, events[0].Level)
	assert.Equal(t, "500", events[0].Tags["http.status"])
	assert.Equal(t, "GET /api/v1/assets/{id}", events[0].Tags["route"])
	assert.Equal(t, "HTTP 500 internal_error on GET /api/v1/assets/{id}", events[0].Message, "no error detail leaves for a third party")
	assert.Equal(t, "req-1", events[0].Tags["request_id"])
}

func TestCaptureServerError_SkipsRequestsWithoutHub(t *testing.T) {
	// A request with no hub on its context is one sentryhttp did not wrap:
	// the outer panic recovery's 500, whose panic sentryhttp already sent.
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	_, transport := newTestHub(t, clock)
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	CaptureServerError(req, http.StatusInternalServerError, "internal_error", "req-1")
	assert.Empty(t, transport.Events())
}
