package scandevices_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pashagolub/pgxmock/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/handlers/scandevices"
	"github.com/trakrf/platform/backend/internal/liveness"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// These tests need no database: the pool is a mock and the tracker is real.
//
// The tracker follows devices 1 and 2 from livenessStart with a threshold of
// one minute. Device 1 was heard after 30 seconds. Device 2 was never heard, so
// it went silent at the threshold. Device 3 is not tracked.
const (
	livenessOrg = 7
	heardAt     = "2026-12-22T12:00:30Z"
	silentAt    = "2026-12-22T12:01:00Z"
)

var livenessStart = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func livenessTracker() *liveness.Tracker {
	now := livenessStart
	gens := map[int]uint64{} // the timer each device has, to run its check by hand
	tracker := liveness.New(func() time.Time { return now },
		func(_ time.Duration, id int, gen uint64) { gens[id] = gen },
		func(liveness.Event) {})
	tracker.Sync([]liveness.Device{{ID: 1, Threshold: time.Minute}, {ID: 2, Threshold: time.Minute}})
	tracker.Heard(1, livenessStart.Add(30*time.Second))
	now = livenessStart.Add(time.Minute)
	tracker.Expire(2, gens[2])
	return tracker
}

func livenessHandler(t *testing.T) (*scandevices.Handler, pgxmock.PgxPoolIface) {
	t.Helper()
	mock, err := pgxmock.NewPool()
	require.NoError(t, err)
	t.Cleanup(mock.Close)
	return scandevices.NewHandler(storage.NewWithPool(mock), nil), mock
}

// deviceRows is one scan_devices row for each id, in the column order of the
// storage queries.
func deviceRows(ids ...int) *pgxmock.Rows {
	rows := pgxmock.NewRows([]string{"id", "org_id", "name", "type", "transport", "publish_topic",
		"serial_number", "model", "description", "metadata",
		"valid_from", "valid_to", "is_active", "created_at", "updated_at", "deleted_at"})
	for _, id := range ids {
		rows.AddRow(id, livenessOrg, "Gateway", "gl_s10", "mqtt", nil,
			nil, nil, "", map[string]any{},
			livenessStart, nil, true, livenessStart, nil, nil)
	}
	return rows
}

// expectOrgQuery expects one storage call: a transaction with the org set, and
// one query in it.
func expectOrgQuery(mock pgxmock.PgxPoolIface, rows *pgxmock.Rows, sql string, args ...any) {
	mock.ExpectBegin()
	mock.ExpectExec("SET LOCAL app.current_org_id = 7").WillReturnResult(pgxmock.NewResult("SET", 0))
	mock.ExpectQuery(sql).WithArgs(args...).WillReturnRows(rows)
	mock.ExpectCommit()
}

// livenessServe sends one request as livenessOrg and decodes the "data" value
// of the 200 response into data.
func livenessServe(t *testing.T, h *scandevices.Handler, method, path, body string, data any) {
	t.Helper()
	r := chi.NewRouter()
	h.RegisterRoutes(r, func(next http.Handler) http.Handler { return next })
	orgID := livenessOrg
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserClaimsKey, &jwt.Claims{CurrentOrgID: &orgID}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := struct {
		Data any `json:"data"`
	}{Data: data}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
}

// assertLiveness checks the two liveness keys of one device in a response.
// An empty want means that the key must be absent, not null and not a zero time.
func assertLiveness(t *testing.T, device map[string]any, lastHeard, silentSince string) {
	t.Helper()
	for key, want := range map[string]string{"last_heard_at": lastHeard, "silent_since": silentSince} {
		if want == "" {
			assert.NotContains(t, device, key)
		} else {
			assert.Equal(t, want, device[key], key)
		}
	}
}

func TestLiveness_List(t *testing.T) {
	h, mock := livenessHandler(t)
	h.WithLiveness(livenessTracker())
	expectOrgQuery(mock, deviceRows(1, 2, 3), "FROM trakrf.scan_devices", livenessOrg, 50, 0)
	expectOrgQuery(mock, pgxmock.NewRows([]string{"count"}).AddRow(3), "SELECT COUNT", livenessOrg)

	var devices []map[string]any
	livenessServe(t, h, http.MethodGet, "/api/v1/scan-devices", "", &devices)

	require.Len(t, devices, 3)
	assertLiveness(t, devices[0], heardAt, "")  // heard, not silent
	assertLiveness(t, devices[1], "", silentAt) // silent, never heard
	assertLiveness(t, devices[2], "", "")       // not tracked
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLiveness_Get(t *testing.T) {
	h, mock := livenessHandler(t)
	h.WithLiveness(livenessTracker())
	expectOrgQuery(mock, deviceRows(2), "FROM trakrf.scan_devices", 2, livenessOrg)

	var device map[string]any
	livenessServe(t, h, http.MethodGet, "/api/v1/scan-devices/2", "", &device)

	assertLiveness(t, device, "", silentAt)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLiveness_Update(t *testing.T) {
	h, mock := livenessHandler(t)
	h.WithLiveness(livenessTracker())
	expectOrgQuery(mock, deviceRows(1), "UPDATE trakrf.scan_devices", 1, livenessOrg, "Dock")

	var device map[string]any
	livenessServe(t, h, http.MethodPatch, "/api/v1/scan-devices/1", `{"name":"Dock"}`, &device)

	assertLiveness(t, device, heardAt, "")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// With MQTT ingestion off there is no tracker, and no handler option is set.
func TestLiveness_NoTracker(t *testing.T) {
	h, mock := livenessHandler(t)
	expectOrgQuery(mock, deviceRows(1), "FROM trakrf.scan_devices", 1, livenessOrg)

	var device map[string]any
	livenessServe(t, h, http.MethodGet, "/api/v1/scan-devices/1", "", &device)

	assertLiveness(t, device, "", "")
	assert.NoError(t, mock.ExpectationsWereMet())
}
