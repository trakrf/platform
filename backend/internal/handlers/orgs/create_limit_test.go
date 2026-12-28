package orgs_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/handlers/orgs"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// A failed attempt (here a 400, which keeps the test off the database) gets
// its token back, so it never locks the user out. That a success is charged
// is covered by the middleware's own tests.
func TestCreateLimit_FailedAttemptsDoNotUseTheQuota(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-create-limit")
	lim := ratelimit.NewLimiter(ratelimit.Config{Quota: 2, Window: 24 * time.Hour, Burst: 2})
	t.Cleanup(lim.Close)

	handler := orgs.NewHandler(nil, nil, nil).WithCreateLimit(lim)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth)
		r.Use(middleware.ContentType)
		handler.RegisterRoutes(r, roleStore{}, func(next http.Handler) http.Handler { return next })
	})

	create := func(userID int) int {
		token, err := jwt.Generate(userID, "someone@example.test", nil, time.Time{})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/orgs", bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	for i := 0; i < 5; i++ {
		require.Equalf(t, http.StatusBadRequest, create(7), "failed attempt %d is not charged", i+1)
	}
	d := lim.Allow("7")
	require.Equal(t, 1, d.Remaining, "both tokens were still there before this probe")
}
