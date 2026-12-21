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

// The cap sits in front of the handler. A body that fails validation (400)
// keeps the test off the database and still shows the attempt was charged.
func TestCreateLimit_CapsOrgCreationPerUser(t *testing.T) {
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
		token, err := jwt.Generate(userID, "someone@example.test", nil)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/orgs", bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	require.Equal(t, http.StatusBadRequest, create(7))
	require.Equal(t, http.StatusBadRequest, create(7))
	require.Equal(t, http.StatusTooManyRequests, create(7), "third attempt in a day is refused")
	require.Equal(t, http.StatusBadRequest, create(8), "another user has their own cap")
}
