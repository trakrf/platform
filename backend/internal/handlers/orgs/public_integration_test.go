//go:build integration
// +build integration

package orgs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/handlers/orgs"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models/apikey"
	orgsservice "github.com/trakrf/platform/backend/internal/services/orgs"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

func TestGetOrgMe_ValidAPIKey(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-public")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)

	var userID int
	err := pool.QueryRow(context.Background(), `
		INSERT INTO trakrf.users (name, email, password_hash)
		VALUES ('pub', 'pub@example.com', 'stub') RETURNING id`,
	).Scan(&userID)
	require.NoError(t, err)

	key, err := store.CreateAPIKey(context.Background(), orgID, "pub-key", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)
	exp := time.Now().Add(15 * time.Minute)
	token, err := jwt.GenerateAccessToken(key.JTI, orgID, []string{"assets:read"}, &exp)
	require.NoError(t, err)

	service := orgsservice.NewService(pool, store, nil)
	handler := orgs.NewHandler(store, service, nil)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.With(middleware.APIKeyAuth(store)).Get("/api/v1/orgs/me", handler.GetOrgMe)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	data, ok := body["data"].(map[string]any)
	require.True(t, ok, "expected top-level `data` object, got %s", w.Body.String())
	assert.Equal(t, float64(orgID), data["id"])
	assert.Equal(t, "Test Organization", data["name"])
	assert.NotContains(t, body, "id", "bare-object shape must be gone")
	assert.NotContains(t, body, "name", "bare-object shape must be gone")

	// TRA-719 / BB35 A5: scopes and api_key_id surface on the response so
	// integrators can self-inspect their bearer without decoding the JWT.
	scopes, ok := data["scopes"].([]any)
	require.True(t, ok, "scopes must be a JSON array, got %v", data["scopes"])
	require.Len(t, scopes, 1)
	assert.Equal(t, "assets:read", scopes[0])
	assert.Equal(t, key.JTI, data["api_key_id"],
		"api_key_id must equal the api_keys row's jti (the JWT sub claim)")
}

func TestGetOrgMe_SessionTokenRejected(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-public")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)

	sessionToken, err := jwt.Generate(1, "u@e.com", intPtr(42), time.Time{})
	require.NoError(t, err)

	service := orgsservice.NewService(pool, store, nil)
	handler := orgs.NewHandler(store, service, nil)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.With(middleware.APIKeyAuth(store)).Get("/api/v1/orgs/me", handler.GetOrgMe)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/me", nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func intPtr(i int) *int { return &i }
