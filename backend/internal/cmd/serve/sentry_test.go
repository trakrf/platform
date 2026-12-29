package serve

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/errtrack"
	apierrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

func TestInitSentry_WarnsWhenDSNEmpty(t *testing.T) {
	var buf bytes.Buffer
	log := zerolog.New(&buf).Level(zerolog.WarnLevel)

	initSentry(&log, "", "production", "v1.0.0")

	assert.Contains(t, buf.String(), `"level":"warn"`)
	assert.Contains(t, buf.String(), "Sentry disabled: SENTRY_DSN is not set")
}

func TestInitSentry_AnnouncesItselfAtProdLogLevel(t *testing.T) {
	// Prod logs at warn, so an info line would be filtered out and "is Sentry
	// on?" could not be answered from the pod's logs.
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })
	var buf bytes.Buffer
	log := zerolog.New(&buf).Level(zerolog.WarnLevel)

	initSentry(&log, "https://public@example.invalid/1", "production", "v1.0.0")

	assert.Contains(t, buf.String(), "Sentry initialized")
	assert.Contains(t, buf.String(), `"environment":"production"`)
}

func TestRecoverAndReport_ReportsHandlerPanicOnce(t *testing.T) {
	transport := &sentry.MockTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:       "https://public@example.invalid/1",
		Transport: transport,
	})
	require.NoError(t, err)
	sentry.CurrentHub().BindClient(client)
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })

	h := recoverAndReport(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("handler blew up")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))

	assert.Equal(t, http.StatusInternalServerError, rec.Code, "the panic still becomes a 500")
	events := transport.Events()
	require.Len(t, events, 1, "the panic is reported once, not again as a 500")
	assert.Contains(t, events[0].Message, "handler blew up")
}

func TestWarnIfFrontendSentryOff(t *testing.T) {
	var buf bytes.Buffer
	log := zerolog.New(&buf).Level(zerolog.WarnLevel)

	warnIfFrontendSentryOff(&log, "https://public@o1.ingest.sentry.io/2")
	assert.Empty(t, buf.String(), "a set DSN is not worth a warning")

	warnIfFrontendSentryOff(&log, "")
	assert.Contains(t, buf.String(), "Frontend Sentry disabled: FRONTEND_SENTRY_DSN is not set")
}

// TestSentryEvents_CarryNoRequestBodyOrQuery sends a login-shaped request
// through the real sentryhttp wrapper, so the request is attached to the event
// the way it is in production, and checks what would leave for Sentry.
func TestSentryEvents_CarryNoRequestBodyOrQuery(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"5xx response": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			httputil.WriteJSONError(w, r, http.StatusInternalServerError, apierrors.ErrInternal, "boom", "req-1")
		},
		"handler panic": func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			panic("login blew up")
		},
	}
	for name, handler := range cases {
		t.Run(name, func(t *testing.T) {
			transport := &sentry.MockTransport{}
			limiter := errtrack.NewLimiter(sentryRepeatWindow, time.Now)
			client, err := sentry.NewClient(sentry.ClientOptions{
				Dsn:        "https://public@example.invalid/1",
				Transport:  transport,
				BeforeSend: limiter.BeforeSend,
			})
			require.NoError(t, err)
			sentry.CurrentHub().BindClient(client)
			t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })

			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login?token=QUERYTOK",
				strings.NewReader(`{"email":"a@b.c","password":"PROBEPW"}`))
			req.Header.Set("Content-Type", "application/json")
			recoverAndReport(handler).ServeHTTP(httptest.NewRecorder(), req)

			events := transport.Events()
			require.Len(t, events, 1)
			require.NotNil(t, events[0].Request, "the request is still attached, minus its data")
			assert.Equal(t, http.MethodPost, events[0].Request.Method)
			assert.Empty(t, events[0].Request.Data, "no request body leaves for a third party")
			assert.Empty(t, events[0].Request.QueryString, "no query string leaves for a third party")
		})
	}
}

func TestSentryEvents_DifferentNilDereferencesAreBothSent(t *testing.T) {
	transport := &sentry.MockTransport{}
	limiter := errtrack.NewLimiter(sentryRepeatWindow, time.Now)
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:        "https://public@example.invalid/1",
		Transport:  transport,
		BeforeSend: limiter.BeforeSend,
	})
	require.NoError(t, err)
	sentry.CurrentHub().BindClient(client)
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })

	var nilMap map[string]*int
	a := recoverAndReport(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { _ = *nilMap["a"] }))
	b := recoverAndReport(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { _ = *nilMap["b"] }))
	for _, h := range []http.Handler{a, b} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	}

	assert.Len(t, transport.Events(), 2, "one nil dereference must not hide another")
}
