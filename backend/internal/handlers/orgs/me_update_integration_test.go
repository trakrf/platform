//go:build integration
// +build integration

package orgs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authhandler "github.com/trakrf/platform/backend/internal/handlers/auth"
	"github.com/trakrf/platform/backend/internal/handlers/orgs"
	usershandler "github.com/trakrf/platform/backend/internal/handlers/users"
	"github.com/trakrf/platform/backend/internal/middleware"
	authservice "github.com/trakrf/platform/backend/internal/services/auth"
	orgsservice "github.com/trakrf/platform/backend/internal/services/orgs"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// newMeRouter wires the /users/me routes the way production does: session auth
// plus the content-type gate, registered through the orgs handler.
func newMeRouter(t *testing.T, store *storage.Storage) *chi.Mux {
	t.Helper()
	pool := store.Pool().(*pgxpool.Pool)
	service := orgsservice.NewService(pool, store, nil)
	handler := orgs.NewHandler(store, service, nil)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth)
		r.Use(middleware.ContentType)
		handler.RegisterMeRoutes(r)
	})
	return r
}

func patchMe(t *testing.T, router *chi.Mux, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/users/me", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// TRA-958: the self route takes its user id from the session claims, never
// from the request, so no shape of body edits somebody else's account.
func TestUpdateMe_ChangesOwnName(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "self-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{"name":"Renamed Operator"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Data struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "Renamed Operator", body.Data.Name)
	assert.Equal(t, "self-tra958@example.com", body.Data.Email)
}

func TestUpdateMe_ChangesOwnEmail(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "before-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{"email":"after-tra958@example.com"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Data struct {
			Email string `json:"email"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "after-tra958@example.com", body.Data.Email)
}

func TestUpdateMe_RequiresSession(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)

	rec := patchMe(t, newMeRouter(t, store), "", `{"name":"Nope"}`)

	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}

func TestUpdateMe_DuplicateEmailConflicts(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	seedSessionUser(t, pool, "occupied-tra958@example.com", false)
	token := seedSessionUser(t, pool, "mover2-tra958@example.com", false)

	rec := patchMe(t, newMeRouter(t, store), token, `{"email":"occupied-tra958@example.com"}`)

	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}

func TestUpdateMe_RejectsBlankName(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "blank-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{"name":"   "}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestUpdateMe_RejectsMalformedEmail(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "bademail-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{"email":"not-an-email"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

// An empty patch is a no-op, not an error: the storage layer short-circuits to
// a plain read, and the caller still gets its own profile back.
func TestUpdateMe_EmptyPatchIsNoOp(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "noop-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Data struct {
			Email string `json:"email"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "noop-tra958@example.com", body.Data.Email)
}

// requireWorkingDNS skips when the resolver cannot answer. The guard fails open
// on transient DNS trouble by design, so without a resolver this test would see
// a 200 and report a failure that says nothing about the code.
func requireWorkingDNS(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(ctx, "trakrf.id"); err != nil {
		t.Skipf("no working DNS in this environment, skipping domain-guard test: %v", err)
	}
}

// TRA-958: first-level typo guard. A domain that cannot receive mail is
// rejected at submit time rather than becoming a sign-in address nobody can
// read.
//
// The fixture is a nonexistent subdomain of a domain we control, not an
// RFC 2606 name: .invalid and .example are reserved test domains, which the
// guard deliberately exempts so the rest of the suite keeps working. That
// exemption is exactly what makes them useless here.
func TestUpdateMe_RejectsUndeliverableEmailDomain(t *testing.T) {
	requireWorkingDNS(t)
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "typo-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{"email":"someone@no-such-host-tra958.trakrf.id"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "can't receive mail")
}

// The guard must not reject a name-only edit — it should not even look.
func TestUpdateMe_NameOnlyEditSkipsDomainCheck(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "nameonly-tra958@example.com", false)
	rec := patchMe(t, newMeRouter(t, store), token, `{"name":"Still Fine"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A token from before a password change must not move the account to another
// address: a reset sent there would take the account over.
func TestUpdateMe_RefusesATokenFromBeforeAPasswordChange(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "stale-token@example.com", false)
	_, err := pool.Exec(context.Background(),
		`UPDATE trakrf.users SET password_changed_at = $1 WHERE email = 'stale-token@example.com'`, time.Now())
	require.NoError(t, err)

	rec := patchMe(t, newMeRouter(t, store), token, `{"name":"Taken Over"}`)
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	var name string
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT name FROM trakrf.users WHERE email = 'stale-token@example.com'`).Scan(&name))
	assert.NotEqual(t, "Taken Over", name)
}

func TestUpdateMe_CannotClearAForcedPasswordChange(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-update-me")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)

	token := seedSessionUser(t, pool, "forced@example.com", false)
	_, err := pool.Exec(context.Background(),
		`UPDATE trakrf.users SET must_change_password = TRUE WHERE email = 'forced@example.com'`)
	require.NoError(t, err)

	rec := patchMe(t, newMeRouter(t, store), token, `{"name":"Renamed","must_change_password":false}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var forced bool
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT must_change_password FROM trakrf.users WHERE email = 'forced@example.com'`).Scan(&forced))
	assert.True(t, forced)
}

// A token from before a password change must not be turned into access that
// outlasts it, and a refused org switch must not change the saved org.
func TestStaleSessionCannotGrantLastingAccess(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-stale-session")
	store := testutil.SetupTestDatabase(t)
	pool := store.Pool().(*pgxpool.Pool)
	ctx := context.Background()

	orgID := testutil.CreateTestAccount(t, pool)
	token := seedSessionUser(t, pool, "stale-admin@example.com", true)
	var userID int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT id FROM trakrf.users WHERE email = 'stale-admin@example.com'`).Scan(&userID))
	_, err := pool.Exec(ctx, `INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'admin')`, orgID, userID)
	require.NoError(t, err)

	service := orgsservice.NewService(pool, store, nil)
	handler := orgs.NewHandler(store, service, authservice.NewService(pool, store, nil))
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Auth)
	handler.RegisterRoutes(r, store, passThroughCap)
	handler.RegisterAPIKeyRoutes(r, store)
	handler.RegisterMeRoutes(r)
	usershandler.NewHandler(store).RegisterRoutes(r, middleware.RequireSuperadmin(store))
	authhandler.NewHandler(authservice.NewService(pool, store, nil), store).RegisterRoutes(r, middleware.Auth)

	call := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	org := fmt.Sprintf("/api/v1/orgs/%d", orgID)
	routes := []struct{ method, path, body string }{
		{http.MethodPost, org + "/api-keys", `{"name":"k","scopes":["assets:read"]}`},
		{http.MethodPost, org + "/invitations", `{"email":"friend@example.com","role":"admin"}`},
		{http.MethodPost, org + "/invitations/1/resend", ``},
		{http.MethodPut, fmt.Sprintf("%s/members/%d", org, userID), `{"role":"admin"}`},
		{http.MethodPut, fmt.Sprintf("/api/v1/users/%d", userID), `{"email":"thief@example.com"}`},
		{http.MethodPut, org + "/capabilities", `{"capabilities":[]}`},
		{http.MethodPatch, org + "/entitlement", `{}`},
		{http.MethodPost, "/api/v1/orgs", `{}`},
		{http.MethodDelete, org + "/invitations/1", ``},
		{http.MethodDelete, org + "/api-keys/1", ``},
		{http.MethodDelete, org + "/api-keys/by-jti/5e0c1a52-0000-4000-8000-000000000000", ``},
		{http.MethodPost, "/api/v1/auth/accept-invite", `{}`},
		{http.MethodPost, "/api/v1/admin/waiting-alerts/stop", ``},
		{http.MethodPost, fmt.Sprintf("/api/v1/admin/orgs/%d/waiting-alerts/stop", orgID), ``},
		{http.MethodDelete, org, `{}`},
		{http.MethodDelete, fmt.Sprintf("%s/members/%d", org, userID), ``},
		{http.MethodPost, "/api/v1/users/me/current-org", fmt.Sprintf(`{"org_id":%d}`, orgID)},
		{http.MethodDelete, fmt.Sprintf("/api/v1/users/%d", userID), ``}, // last: it succeeds
	}

	_, err = pool.Exec(ctx, `UPDATE trakrf.users SET password_changed_at = $2 WHERE id = $1`, userID, time.Now())
	require.NoError(t, err)
	for _, rt := range routes {
		assert.Equal(t, http.StatusUnauthorized, call(rt.method, rt.path, rt.body), rt.path)
	}
	var lastOrg *int
	require.NoError(t, pool.QueryRow(ctx, `SELECT last_org_id FROM trakrf.users WHERE id = $1`, userID).Scan(&lastOrg))
	assert.Nil(t, lastOrg, "a refused switch leaves the saved org alone")

	token, err = jwt.Generate(userID, "stale-admin@example.com", nil, time.Time{})
	require.NoError(t, err)
	for _, rt := range routes {
		assert.NotEqual(t, http.StatusUnauthorized, call(rt.method, rt.path, rt.body), "current token: "+rt.path)
	}

	_, err = pool.Exec(ctx, `UPDATE trakrf.users SET deleted_at = NOW() WHERE email IN ('stale-admin@example.com', 'thief@example.com')`)
	require.NoError(t, err)
	for _, rt := range routes {
		assert.Equal(t, http.StatusUnauthorized, call(rt.method, rt.path, rt.body), "deleted user: "+rt.path)
	}
}
