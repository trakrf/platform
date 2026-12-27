package orgs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/handlers/orgs"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// roleStore answers the superadmin check without a database.
type roleStore struct{ superadmin bool }

func (s roleStore) GetUserOrgRole(context.Context, int, int) (models.OrgRole, error) {
	return "", nil
}

func (s roleStore) IsUserSuperadmin(context.Context, int) (bool, error) {
	return s.superadmin, nil
}

func (s roleStore) IsSessionStale(context.Context, int, time.Time) (bool, error) {
	return false, nil
}

type fakeWaitingAlerts struct {
	list        []notificationdelivery.OrgWaiting
	stopped     int
	stoppedOrgs []int
	stoppedAll  int
}

func (f *fakeWaitingAlerts) List(context.Context) ([]notificationdelivery.OrgWaiting, error) {
	return f.list, nil
}

func (f *fakeWaitingAlerts) StopOrg(_ context.Context, orgID int) (int, error) {
	f.stoppedOrgs = append(f.stoppedOrgs, orgID)
	return f.stopped, nil
}

func (f *fakeWaitingAlerts) StopAll(context.Context) (int, error) {
	f.stoppedAll++
	return f.stopped, nil
}

func waitingAlertsRouter(t *testing.T, superadmin bool, alerts *fakeWaitingAlerts) (*chi.Mux, string) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-waiting-alerts")
	token, err := jwt.Generate(7, "someone@example.test", nil, time.Time{})
	require.NoError(t, err)

	handler := orgs.NewHandler(nil, nil, nil).WithWaitingAlerts(alerts)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Group(func(r chi.Router) {
		r.Use(middleware.Auth)
		r.Use(middleware.ContentType)
		handler.RegisterRoutes(r, roleStore{superadmin: superadmin}, func(next http.Handler) http.Handler { return next })
	})
	return r, token
}

func serveWaitingAlerts(r http.Handler, token, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestWaitingAlerts_NonSuperadminIsRefused(t *testing.T) {
	alerts := &fakeWaitingAlerts{stopped: 3}
	r, token := waitingAlertsRouter(t, false, alerts)

	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/waiting-alerts"},
		{http.MethodPost, "/api/v1/admin/waiting-alerts/stop"},
		{http.MethodPost, "/api/v1/admin/orgs/12/waiting-alerts/stop"},
	} {
		w := serveWaitingAlerts(r, token, route.method, route.path)
		assert.Equal(t, http.StatusForbidden, w.Code, "%s %s: %s", route.method, route.path, w.Body.String())
	}
	assert.Empty(t, alerts.stoppedOrgs, "a refused caller must stop nothing")
	assert.Zero(t, alerts.stoppedAll, "a refused caller must stop nothing")
}

func TestWaitingAlerts_SuperadminListsCountsPerOrg(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	alerts := &fakeWaitingAlerts{list: []notificationdelivery.OrgWaiting{
		{OrgID: 12, OrgName: "Acme", Count: 4, OldestWaitingSince: since},
	}}
	r, token := waitingAlertsRouter(t, true, alerts)

	w := serveWaitingAlerts(r, token, http.MethodGet, "/api/v1/admin/waiting-alerts")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"data":[{"org_id":12,"org_name":"Acme","count":4,"oldest_waiting_since":"2026-12-01T09:30:00Z"}]}`, w.Body.String())
}

func TestWaitingAlerts_SuperadminStopsOneOrg(t *testing.T) {
	alerts := &fakeWaitingAlerts{stopped: 3}
	r, token := waitingAlertsRouter(t, true, alerts)

	w := serveWaitingAlerts(r, token, http.MethodPost, "/api/v1/admin/orgs/12/waiting-alerts/stop")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []int{12}, alerts.stoppedOrgs)
	assert.Zero(t, alerts.stoppedAll)
	var body struct {
		Data struct {
			Stopped int `json:"stopped"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, 3, body.Data.Stopped)
}

func TestWaitingAlerts_SuperadminStopsAllOrgs(t *testing.T) {
	alerts := &fakeWaitingAlerts{stopped: 5}
	r, token := waitingAlertsRouter(t, true, alerts)

	w := serveWaitingAlerts(r, token, http.MethodPost, "/api/v1/admin/waiting-alerts/stop")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, alerts.stoppedAll)
	assert.Empty(t, alerts.stoppedOrgs)
	assert.JSONEq(t, `{"data":{"stopped":5}}`, w.Body.String())
}

func TestWaitingAlerts_BadOrgIDIsRejected(t *testing.T) {
	alerts := &fakeWaitingAlerts{}
	r, token := waitingAlertsRouter(t, true, alerts)

	w := serveWaitingAlerts(r, token, http.MethodPost, "/api/v1/admin/orgs/abc/waiting-alerts/stop")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Empty(t, alerts.stoppedOrgs)
}
