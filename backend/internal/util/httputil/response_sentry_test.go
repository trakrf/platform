package httputil_test

import (
	"net/http/httptest"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// hubRequest returns a recording transport and a writer for a request that
// carries a Sentry hub, as sentryhttp gives every request it wraps.
func hubRequest(t *testing.T, path string) (*sentry.MockTransport, func(status int, errType apierrors.ErrorType, detail string)) {
	t.Helper()
	transport := &sentry.MockTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{Dsn: "https://public@example.invalid/1", Transport: transport})
	require.NoError(t, err)
	hub := sentry.NewHub(client, sentry.NewScope())
	r := httptest.NewRequest("GET", path, nil)
	r = r.WithContext(sentry.SetHubOnContext(r.Context(), hub))
	w := httptest.NewRecorder()
	return transport, func(status int, errType apierrors.ErrorType, detail string) {
		httputil.WriteJSONError(w, r, status, errType, detail, "req-1")
	}
}

func TestWriteJSONError_5xxIsReportedWithoutItsDetail(t *testing.T) {
	transport, write := hubRequest(t, "/api/v1/assets")

	write(500, apierrors.ErrInternal, "output device unreachable: http://10.0.0.7/relay")

	events := transport.Events()
	require.Len(t, events, 1)
	assert.NotContains(t, events[0].Message, "10.0.0.7", "the cause stays in our logs, not a third party's")
	assert.Equal(t, "500", events[0].Tags["http.status"])
	assert.Equal(t, "req-1", events[0].Tags["request_id"], "the request id leads to the cause in our logs")
}

func TestWriteJSONError_4xxIsNotReported(t *testing.T) {
	transport, write := hubRequest(t, "/api/v1/assets")

	write(404, apierrors.ErrNotFound, "asset 9 not found")

	assert.Empty(t, transport.Events())
}
