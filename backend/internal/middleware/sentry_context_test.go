package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

func TestSentryContext_SendsUserIDButNotEmail(t *testing.T) {
	transport := &sentry.MockTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{Dsn: "https://public@example.invalid/1", Transport: transport})
	require.NoError(t, err)
	hub := sentry.NewHub(client, sentry.NewScope())

	h := middleware.SentryContext(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		sentry.GetHubFromContext(r.Context()).CaptureMessage("probe")
	}))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := sentry.SetHubOnContext(r.Context(), hub)
	ctx = middleware.WithUserClaimsForTest(ctx, &jwt.Claims{UserID: 42, Email: "someone@example.com"})
	h.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))

	require.Len(t, transport.Events(), 1)
	user := transport.Events()[0].User
	assert.Equal(t, "42", user.ID)
	assert.Empty(t, user.Email, "email stays out of a third party's hands")
}
