//go:build integration
// +build integration

// /reports/asset-locations filters on the last-seen time with seen_after
// (exclusive) and seen_before (inclusive). The filter runs in SQL, in the list
// query and in the count query, so a page and its total_count describe the same
// rows. A filter that runs on one page of rows in the client cannot do that.

package reports

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/testutil"
)

// seenQuery renders the two bounds as a query string. A nil bound is left out.
func seenQuery(after, before *time.Time, extra string) string {
	v := url.Values{}
	if after != nil {
		v.Set("seen_after", after.Format(time.RFC3339Nano))
	}
	if before != nil {
		v.Set("seen_before", before.Format(time.RFC3339Nano))
	}
	q := v.Encode()
	if extra != "" {
		q += "&" + extra
	}
	return q
}

func TestListCurrentLocations_SeenBounds(t *testing.T) {
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	defer testutil.CleanupTestAccounts(t, pool)

	// Whole minutes, so each last_seen survives the round trip through
	// Postgres (microseconds) and can sit exactly on a bound.
	now := time.Now().UTC().Truncate(time.Minute)
	fresh := now.Add(-5 * time.Minute)
	recent := now.Add(-2 * time.Hour)
	stale := now.Add(-10 * 24 * time.Hour)

	loc := seedLocationForReports(t, pool, orgID, "SEEN-LOC", stale.Add(-time.Hour), nil)
	for key, ts := range map[string]time.Time{"SEEN-FRESH": fresh, "SEEN-RECENT": recent, "SEEN-STALE": stale} {
		asset := seedAssetForReports(t, pool, orgID, key, stale.Add(-time.Hour), nil)
		seedScan(t, pool, orgID, asset, loc, ts)
	}
	testutil.RefreshAssetScanLatest(t, pool)
	handler := NewHandler(store)

	dayAgo := now.Add(-24 * time.Hour)
	weekAgo := now.Add(-7 * 24 * time.Hour)
	hourAgo := now.Add(-time.Hour)

	cases := []struct {
		name          string
		after, before *time.Time
		extra         string
		wantKeys      []string
		wantTotal     int
	}{
		{name: "no bound", wantKeys: []string{"SEEN-FRESH", "SEEN-RECENT", "SEEN-STALE"}, wantTotal: 3},
		// One row on the page, two rows in the total: the count query has the
		// predicate too, so the pager describes the filtered list.
		{name: "seen_after with limit=1", after: &dayAgo, extra: "limit=1", wantKeys: []string{"SEEN-FRESH"}, wantTotal: 2},
		{name: "seen_before", before: &weekAgo, wantKeys: []string{"SEEN-STALE"}, wantTotal: 1},
		{name: "both bounds", after: &dayAgo, before: &hourAgo, wantKeys: []string{"SEEN-RECENT"}, wantTotal: 1},
		{name: "seen_after is exclusive", after: &recent, wantKeys: []string{"SEEN-FRESH"}, wantTotal: 1},
		{name: "seen_before is inclusive", before: &recent, wantKeys: []string{"SEEN-RECENT", "SEEN-STALE"}, wantTotal: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, resp := doListCurrent(t, handler, orgID, seenQuery(tc.after, tc.before, tc.extra))
			require.Equal(t, http.StatusOK, code)
			assert.ElementsMatch(t, tc.wantKeys, collectAssetKeys(resp.Data))
			assert.Equal(t, tc.wantTotal, resp.TotalCount)
		})
	}
}

func TestListCurrentLocations_SeenBounds_InvalidTimestamp400(t *testing.T) {
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	defer testutil.CleanupTestAccounts(t, pool)

	router := setupTemporalReportsRouter(NewHandler(store))

	for _, param := range []string{"seen_after", "seen_before"} {
		t.Run(param, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet,
				"/api/v1/reports/asset-locations?"+param+"=yesterday", nil)
			req = withReportsOrg(req, orgID)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var resp errorFieldsResp
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.Equal(t, "validation_error", resp.Error.Type)
			require.NotEmpty(t, resp.Error.Fields)
			assert.Equal(t, param, resp.Error.Fields[0].Field)
			assert.Equal(t, "invalid_value", resp.Error.Fields[0].Code)
		})
	}
}
