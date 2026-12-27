//go:build integration
// +build integration

package orgs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/handlers/orgs"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models/apikey"
	orgsservice "github.com/trakrf/platform/backend/internal/services/orgs"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/apisecret"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// seedAdminUser inserts a user with admin role in the org and returns (userID, sessionJWT).
func seedAdminUser(t *testing.T, pool *pgxpool.Pool, orgID int) (int, string) {
	t.Helper()
	var userID int
	err := pool.QueryRow(context.Background(), `
        INSERT INTO trakrf.users (name, email, password_hash)
        VALUES ('admin', 'admin@example.com', 'stub') RETURNING id`,
	).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
        INSERT INTO trakrf.org_users (org_id, user_id, role)
        VALUES ($1, $2, 'admin')`, orgID, userID)
	require.NoError(t, err)

	token, err := jwt.Generate(userID, "admin@example.com", &orgID, time.Time{})
	require.NoError(t, err)
	return userID, token
}

// newAdminRouter wires the api-keys routes under EitherAuth so tests can
// exercise both session and api-key auth paths. This mirrors the production
// layout in cmd/serve/router.go: api-keys routes live in their own EitherAuth
// group separate from the session-only org subtree.
func newAdminRouter(t *testing.T, store *storage.Storage) *chi.Mux {
	t.Helper()
	pool := store.Pool().(*pgxpool.Pool)
	service := orgsservice.NewService(pool, store, nil)
	handler := orgs.NewHandler(store, service, nil)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Group(func(r chi.Router) {
		r.Use(middleware.EitherAuth(store))
		handler.RegisterAPIKeyRoutes(r, store)
	})
	return r
}

// mintKeysAdminAPIKey inserts a DB row and returns a short-lived access-token
// Bearer for it (the post-TRA-847 credential) plus the row id.
func mintKeysAdminAPIKey(t *testing.T, store *storage.Storage, orgID, userID int) (string, int) {
	t.Helper()
	secret, err := apisecret.Generate()
	require.NoError(t, err)
	key, err := store.CreateAPIKey(context.Background(), orgID, "bootstrap admin", apisecret.Hash(secret),
		[]string{"keys:admin"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)
	exp := time.Now().Add(15 * time.Minute)
	signed, err := jwt.GenerateAccessToken(key.JTI, orgID, []string{"keys:admin"}, &exp)
	require.NoError(t, err)
	return signed, key.ID
}

func TestCreateAPIKey_Admin(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	body := map[string]any{
		"name":   "TeamCentral sync",
		"scopes": []string{"assets:read", "locations:read"},
	}
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var envelope struct {
		Data apikey.APIKeyCreateResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	// Response must be wrapped in {"data": {...}}; a top-level "key" field must NOT exist.
	var flat map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &flat))
	assert.NotContains(t, flat, "key", "response must be wrapped in data envelope")
	resp := envelope.Data
	assert.Equal(t, "TeamCentral sync", resp.Name)
	assert.Equal(t, []string{"assets:read", "locations:read"}, resp.Scopes)

	// client_id is the row jti; client_secret is an opaque secret shown once,
	// never a JWT.
	assert.NotEmpty(t, resp.ClientID)
	assert.True(t, strings.HasPrefix(resp.ClientSecret, "trakrf_"), "client_secret must be opaque, got %q", resp.ClientSecret)
	assert.NotEqual(t, 2, strings.Count(resp.ClientSecret, "."), "client_secret must not be a JWT")
}

func TestCreateAPIKey_NonAdminForbidden(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)

	var userID int
	err := pool.QueryRow(context.Background(), `
        INSERT INTO trakrf.users (name, email, password_hash)
        VALUES ('viewer', 'v@example.com', 'stub') RETURNING id`,
	).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
        INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'operator')`,
		orgID, userID)
	require.NoError(t, err)

	token, err := jwt.Generate(userID, "v@example.com", &orgID, time.Time{})
	require.NoError(t, err)

	r := newAdminRouter(t, store)

	body := map[string]any{"name": "x", "scopes": []string{"assets:read"}}
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestListAPIKeys_ExcludesRevoked(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, sessionToken := seedAdminUser(t, pool, orgID)

	active, err := store.CreateAPIKey(context.Background(), orgID, "active", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)
	revoked, err := store.CreateAPIKey(context.Background(), orgID, "revoked", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)
	require.NoError(t, store.RevokeAPIKey(context.Background(), orgID, revoked.ID))

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var out struct {
		Data []apikey.APIKeyListItem `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Data, 1)
	assert.Equal(t, active.ID, out.Data[0].ID)
	assert.NotEmpty(t, out.Data[0].JTI, "list response must include jti for disambiguation")
	assert.Equal(t, active.JTI, out.Data[0].JTI, "jti in response should match the stored row")
	assert.NotContains(t, w.Body.String(), "eyJ")
}

func TestCreateAPIKey_SoftCap(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, sessionToken := seedAdminUser(t, pool, orgID)

	for i := 0; i < apikey.ActiveKeyCap; i++ {
		_, err := store.CreateAPIKey(context.Background(), orgID, "k", "testhash",
			[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
		require.NoError(t, err)
	}

	r := newAdminRouter(t, store)

	body := map[string]any{"name": "over-cap", "scopes": []string{"assets:read"}}
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "10")
}

func TestRevokeAPIKey(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, sessionToken := seedAdminUser(t, pool, orgID)

	key, err := store.CreateAPIKey(context.Background(), orgID, "to-revoke", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/%d", orgID, key.ID), nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusNoContent, w.Code)

	// Second delete on same id → 404
	req2 := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/%d", orgID, key.ID), nil)
	req2.Header.Set("Authorization", "Bearer "+sessionToken)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusNotFound, w2.Code)
}

// TestRevokeAPIKey_CrossOrgReturns404 verifies that admin of org1 cannot revoke
// a key belonging to org2, even if they know its numeric id. The explicit
// WHERE org_id filter in storage.RevokeAPIKey enforces isolation.
func TestRevokeAPIKey_CrossOrgReturns404(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)

	org1 := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, org1)

	// Second org via raw SQL (CreateTestAccount uses a unique identifier, so one call max)
	var org2 int
	err := pool.QueryRow(context.Background(),
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Org 2', 'org-2', true) RETURNING id`,
	).Scan(&org2)
	require.NoError(t, err)

	// Create a creator user for org2's key (any user will do for FK)
	var creatorID int
	err = pool.QueryRow(context.Background(), `
		INSERT INTO trakrf.users (name, email, password_hash)
		VALUES ('creator2', 'creator2@example.com', 'stub') RETURNING id`,
	).Scan(&creatorID)
	require.NoError(t, err)

	// Key belonging to org2
	victimKey, err := store.CreateAPIKey(context.Background(), org2, "victim", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &creatorID}, nil)
	require.NoError(t, err)

	r := newAdminRouter(t, store)

	// Admin of org1 tries to delete via /orgs/{org1}/api-keys/{victimKey.ID} — RBAC passes,
	// but the handler's RevokeAPIKey call filters WHERE org_id=org1 AND id=victimKey.ID → 0 rows.
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/%d", org1, victimKey.ID), nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)

	// Verify the victim key is still active in org2
	list, err := store.ListActiveAPIKeys(context.Background(), org2)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, victimKey.ID, list[0].ID)
}

func TestListAPIKeys_PaginationEnvelope(t *testing.T) {
	t.Setenv("JWT_SECRET", "tra503-apikeys-paginate")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, sessionToken := seedAdminUser(t, pool, orgID)

	for i := 0; i < 3; i++ {
		_, err := store.CreateAPIKey(context.Background(), orgID,
			fmt.Sprintf("p503-k%d", i),
			"testhash",
			[]string{"assets:read"},
			apikey.Creator{UserID: &userID},
			nil)
		require.NoError(t, err)
		time.Sleep(2 * time.Millisecond)
	}

	r := newAdminRouter(t, store)
	url := fmt.Sprintf("/api/v1/orgs/%d/api-keys?limit=2&offset=0", orgID)
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.EqualValues(t, 2, body["limit"])
	assert.EqualValues(t, 0, body["offset"])
	assert.EqualValues(t, 3, body["total_count"])
	data := body["data"].([]any)
	require.Len(t, data, 2)
}

func TestCreateAPIKey_EmptyBody_CleanMessage(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(nil))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	body := w.Body.String()
	assert.NotContains(t, body, "EOF", "raw decoder error must not leak to clients")
	assert.NotContains(t, body, "unexpected end", "raw decoder error must not leak to clients")

	var resp struct {
		Error struct {
			Type   string `json:"type"`
			Title  string `json:"title"`
			Detail string `json:"detail"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "bad_request", resp.Error.Type)
	assert.Equal(t, "Bad request", resp.Error.Title, "title is fixed per error.type (TRA-579 D-6)")
	assert.Equal(t, "Invalid JSON body", resp.Error.Detail,
		"detail carries the per-call message; runtime decoder text must not leak (asserts above)")
}

func TestCreateAPIKey_ValidationFailed_JSONFieldNames(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-crud")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	// Valid JSON, missing required name and scopes fields.
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID),
		bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	body := w.Body.String()
	assert.NotContains(t, body, "CreateAPIKeyRequest", "raw validator output must not leak Go struct name")
	assert.NotContains(t, body, "'Name'", "field names must be JSON names, not Go struct names")
	assert.NotContains(t, body, "'Scopes'", "field names must be JSON names, not Go struct names")

	var resp struct {
		Error struct {
			Type   string `json:"type"`
			Fields []struct {
				Field string `json:"field"`
				Code  string `json:"code"`
			} `json:"fields"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "validation_error", resp.Error.Type)

	fieldNames := make([]string, 0, len(resp.Error.Fields))
	for _, f := range resp.Error.Fields {
		fieldNames = append(fieldNames, f.Field)
	}
	assert.Contains(t, fieldNames, "name")
	assert.Contains(t, fieldNames, "scopes")
}

// TestCreateAPIKey_RejectsScansWrite pins the TRA-571 contract: the public
// CreateAPIKey handler must reject scans:write because the scope is no
// longer in apikey.ValidScopes. Internal handlers still reference the
// literal "scans:write" string against JWT claims (router.go RequireScope
// and inventory/save.go @Security annotation), but no new key may be
// minted with it via the public surface.
func TestCreateAPIKey_RejectsScansWrite(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-tra571")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	body := []byte(`{"name":"tra-571-guard","scopes":["scans:write"]}`)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID),
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	var resp struct {
		Error struct {
			Type   string `json:"type"`
			Title  string `json:"title"`
			Detail string `json:"detail"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "validation_error", resp.Error.Type)
	assert.Equal(t, "Validation failed", resp.Error.Title)
	assert.Contains(t, resp.Error.Detail, "scans:write",
		"detail must name the offending scope so the integrator knows what to remove")
}

// TestCreateAPIKey_AcceptsTrackingRead is the positive companion: tracking:read
// is the canonical name for the scope that gates both /assets/{id}/history
// (time-series) and /reports/asset-locations (current-state snapshot).
func TestCreateAPIKey_AcceptsTrackingRead(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-tracking-read")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	body := []byte(`{"name":"tracking-read-positive","scopes":["tracking:read"]}`)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID),
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestCreateAPIKey_ByAPIKeyPrincipal(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-keys-admin")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, parentID := mintKeysAdminAPIKey(t, store, orgID, userID)

	r := newAdminRouter(t, store)

	body := map[string]any{
		"name":   "minted-by-key",
		"scopes": []string{"assets:read"},
	}
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// The new row must have created_by NULL and created_by_key_id = parentID.
	var createdBy *int
	var createdByKeyID *int
	err := pool.QueryRow(context.Background(),
		`SELECT created_by, created_by_key_id FROM trakrf.api_keys WHERE name = 'minted-by-key'`,
	).Scan(&createdBy, &createdByKeyID)
	require.NoError(t, err)
	assert.Nil(t, createdBy, "session user must be NULL when minted by api-key")
	require.NotNil(t, createdByKeyID)
	assert.Equal(t, parentID, *createdByKeyID)
}

func TestCreateAPIKey_KeysAdminMintsKeysAdmin(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-keys-admin")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, _ := mintKeysAdminAPIKey(t, store, orgID, userID)

	r := newAdminRouter(t, store)

	body := map[string]any{
		"name":   "rotated-admin",
		"scopes": []string{"keys:admin"},
	}
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var scopes []string
	err := pool.QueryRow(context.Background(),
		`SELECT scopes FROM trakrf.api_keys WHERE name = 'rotated-admin'`,
	).Scan(&scopes)
	require.NoError(t, err)
	assert.Contains(t, scopes, "keys:admin")
}

func TestListAPIKeys_ByAPIKeyPrincipal(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-keys-admin")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, _ := mintKeysAdminAPIKey(t, store, orgID, userID)

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), nil)
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var out struct {
		Data []apikey.APIKeyListItem `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Data, 1, "should see the admin key itself in the list")
	// The admin key was minted by a user, so CreatedBy is non-nil, CreatedByKeyID is nil.
	assert.NotNil(t, out.Data[0].CreatedBy)
	assert.Nil(t, out.Data[0].CreatedByKeyID)
}

func TestRevokeAPIKey_ByAPIKeyPrincipal(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-keys-admin")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, _ := mintKeysAdminAPIKey(t, store, orgID, userID)

	// Create a separate data key to revoke.
	dataKey, err := store.CreateAPIKey(context.Background(), orgID, "target", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/%d", orgID, dataKey.ID), nil)
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

// Mirror of TestRevokeAPIKey_ByAPIKeyPrincipal but using the target key's JTI
// instead of its integer id.
func TestRevokeAPIKey_ByJTI_ByAPIKeyPrincipal(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-revoke-jti-keys-admin")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, _ := mintKeysAdminAPIKey(t, store, orgID, userID)

	// Create a separate data key to revoke.
	dataKey, err := store.CreateAPIKey(context.Background(), orgID, "target", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/by-jti/%s", orgID, dataKey.JTI), nil)
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestCreateAPIKey_ResponseIncludesClientID(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-create-jti")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	body := map[string]any{
		"name":   "needs-jti",
		"scopes": []string{"assets:read"},
	}
	buf, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var envelope struct {
		Data apikey.APIKeyCreateResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	resp := envelope.Data

	// client_id is the api_keys.jti (UUID) used as the client_credentials client_id.
	require.NotEmpty(t, resp.ClientID, "create response must include client_id")
	_, err := uuid.Parse(resp.ClientID)
	require.NoError(t, err, "client_id must be the row's UUID jti")
}

func TestRevokeAPIKey_ByJTI(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-revoke-jti")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, sessionToken := seedAdminUser(t, pool, orgID)

	key, err := store.CreateAPIKey(context.Background(), orgID, "to-revoke-jti", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, key.JTI)

	r := newAdminRouter(t, store)

	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/by-jti/%s", orgID, key.JTI), nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// Second delete on same jti → 404
	req2 := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/by-jti/%s", orgID, key.JTI), nil)
	req2.Header.Set("Authorization", "Bearer "+sessionToken)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusNotFound, w2.Code)
}

func TestRevokeAPIKey_ByJTI_CrossOrgReturns404(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-revoke-jti-cross-org")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)

	org1 := testutil.CreateTestAccount(t, pool)
	var org2 int
	err := pool.QueryRow(context.Background(),
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Org 2', 'org-2-jti-handler', true) RETURNING id`,
	).Scan(&org2)
	require.NoError(t, err)

	userID, _ := seedAdminUser(t, pool, org1)
	_, sessionToken2 := seedAdminUser2(t, pool, org2)

	// Create the target key in org1.
	key, err := store.CreateAPIKey(context.Background(), org1, "org1-target", "testhash",
		[]string{"assets:read"}, apikey.Creator{UserID: &userID}, nil)
	require.NoError(t, err)

	r := newAdminRouter(t, store)

	// org2 admin tries to revoke an org1 key by jti.
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/by-jti/%s", org2, key.JTI), nil)
	req.Header.Set("Authorization", "Bearer "+sessionToken2)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)

	// Victim key in org1 must still be active.
	list, err := store.ListActiveAPIKeys(context.Background(), org1)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, key.ID, list[0].ID)
}

// seedAdminUser2 mirrors seedAdminUser but with a distinct email so two admins
// can coexist in the same test database.
func seedAdminUser2(t *testing.T, pool *pgxpool.Pool, orgID int) (int, string) {
	t.Helper()
	var userID int
	err := pool.QueryRow(context.Background(), `
        INSERT INTO trakrf.users (name, email, password_hash)
        VALUES ('admin2', 'admin2@example.com', 'stub') RETURNING id`,
	).Scan(&userID)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
        INSERT INTO trakrf.org_users (org_id, user_id, role)
        VALUES ($1, $2, 'admin')`, orgID, userID)
	require.NoError(t, err)

	token, err := jwt.Generate(userID, "admin2@example.com", &orgID, time.Time{})
	require.NoError(t, err)
	return userID, token
}

// A keys:admin key is allowed to revoke its own JTI; the subsequent request with
// that key should 401 because the token is now revoked.
func TestRevokeAPIKey_KeyRevokesItself(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-keys-admin")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, adminKeyID := mintKeysAdminAPIKey(t, store, orgID, userID)

	r := newAdminRouter(t, store)

	// 1. Revoke self — should succeed.
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/%d", orgID, adminKeyID), nil)
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// 2. Next call with the same (now-revoked) token — should 401.
	req2 := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), nil)
	req2.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusUnauthorized, w2.Code)
}

func TestRevokeAPIKey_InvalidFormat(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-revoke-bad-format")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	_, sessionToken := seedAdminUser(t, pool, orgID)

	r := newAdminRouter(t, store)

	// TRA-618 §S4: path-param failures surface as validation_error + fields[].
	cases := []struct {
		raw      string
		wantCode string
	}{
		{"foo", "invalid_value"},
		{"12-not-a-uuid", "invalid_value"},
		{"abc123", "invalid_value"},
		{"123.456", "invalid_value"},
		// Negative parses but is below min(1) — same envelope, code: too_small.
		{"-1", "too_small"},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete,
				fmt.Sprintf("/api/v1/orgs/%d/api-keys/%s", orgID, tc.raw), nil)
			req.Header.Set("Authorization", "Bearer "+sessionToken)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

			var resp struct {
				Error struct {
					Type   string `json:"type"`
					Fields []struct {
						Field string `json:"field"`
						Code  string `json:"code"`
					} `json:"fields"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, "validation_error", resp.Error.Type)
			require.Len(t, resp.Error.Fields, 1)
			assert.Equal(t, "key_id", resp.Error.Fields[0].Field)
			assert.Equal(t, tc.wantCode, resp.Error.Fields[0].Code)
		})
	}
}

// Mirror of TestRevokeAPIKey_KeyRevokesItself but using the JWT's jti instead
// of the integer id. The middleware authenticates BEFORE the handler runs, so
// this should behave identically.
func TestRevokeAPIKey_KeyRevokesItself_ByJTI(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-self-revoke-jti")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	userID, _ := seedAdminUser(t, pool, orgID)
	adminKeyJWT, _ := mintKeysAdminAPIKey(t, store, orgID, userID)

	// Pull the jti out of the JWT we just minted. The UUID is in `sub`.
	claims, err := jwt.ValidateAccessToken(adminKeyJWT)
	require.NoError(t, err)
	require.NotEmpty(t, claims.Subject)

	r := newAdminRouter(t, store)

	// 1. Revoke self by jti — should succeed.
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys/by-jti/%s", orgID, claims.Subject), nil)
	req.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

	// 2. Next call with the same (now-revoked) token — should 401.
	req2 := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/v1/orgs/%d/api-keys", orgID), nil)
	req2.Header.Set("Authorization", "Bearer "+adminKeyJWT)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusUnauthorized, w2.Code)
}
