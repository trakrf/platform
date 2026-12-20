package serve

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
