package unsubscribe

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/ratelimit"
	"github.com/trakrf/platform/backend/internal/storage"
)

const (
	path     = "/api/v1/notifications/unsubscribe"
	readPath = path + "/state"
	oneClick = path + "/one-click"
	owner    = "olive@x.test"
	boat     = 7
)

// fakeLinks accepts "good" for org 1, delivery 42, and "gone" for a delivery
// that is no longer stored.
type fakeLinks struct{}

func (fakeLinks) Verify(token string) (int, int64, bool) {
	switch token {
	case "good":
		return 1, 42, true
	case "gone":
		return 1, 43, true
	}
	return 0, 0, false
}

func (fakeLinks) PageURL(token string) string { return "https://app.test/#unsubscribe?token=" + token }

// memStore keeps the opt-outs of one address, as storage would.
type memStore struct {
	state         storage.EmailUnsubscribe
	calls, writes int
	failOn        string
}

func (m *memStore) fail(op string) error {
	m.calls++
	if m.failOn == op {
		return errors.New("database is down for " + owner)
	}
	return nil
}

func (m *memStore) GetAlertEmail(_ context.Context, orgID int, id int64) (*storage.AlertEmail, error) {
	if err := m.fail("find"); err != nil {
		return nil, err
	}
	if orgID != 1 || id != 42 {
		return nil, nil
	}
	return &storage.AlertEmail{Address: owner, AssetID: boat, AssetName: "Boat 1", OrgName: "Yard A"}, nil
}

func (m *memStore) GetEmailUnsubscribe(_ context.Context, orgID int, address string, assetID int) (storage.EmailUnsubscribe, error) {
	if err := m.fail("read"); err != nil {
		return storage.EmailUnsubscribe{}, err
	}
	if orgID != 1 || address != owner || assetID != boat {
		return storage.EmailUnsubscribe{}, errors.New("read for the wrong person")
	}
	return m.state, nil
}

func (m *memStore) SetEmailUnsubscribed(_ context.Context, orgID int, address string, assetID *int, off bool) error {
	if err := m.fail("write"); err != nil {
		return err
	}
	if orgID != 1 || address != owner || (assetID != nil && *assetID != boat) {
		return errors.New("write for the wrong person")
	}
	m.writes++
	if assetID == nil {
		m.state.Org = off
	} else {
		m.state.Asset = off
	}
	return nil
}

func newServer(t *testing.T, burst int) (*memStore, func(method, target, contentType, body string) *httptest.ResponseRecorder) {
	t.Helper()
	cfg := ratelimit.DefaultConfig()
	cfg.Burst = burst
	limiter := ratelimit.NewLimiter(cfg)
	t.Cleanup(limiter.Close)
	store := &memStore{}
	router := chi.NewRouter()
	NewHandler(fakeLinks{}, store, limiter).RegisterRoutes(router)
	return store, func(method, target, contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
}

func state(asset, org string) string {
	return `{"data":{"email":"o***@x.test","asset_name":"Boat 1","organization_name":"Yard A",` +
		`"asset_unsubscribed":` + asset + `,"organization_unsubscribed":` + org + `}}`
}

func TestOpeningTheLinkShowsTheStateAndChangesNothing(t *testing.T) {
	store, do := newServer(t, 20)
	w := do(http.MethodPost, readPath, "application/json", `{"token":"good"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, state("false", "false"), w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Zero(t, store.writes)
}

// Access logs keep query strings, and a token in one could be replayed.
func TestThePageNeverSendsItsTokenInTheAddress(t *testing.T) {
	store, do := newServer(t, 20)
	require.Equal(t, http.StatusMethodNotAllowed, do(http.MethodGet, path+"?token=good", "", "").Code)
	require.Equal(t, http.StatusNotFound, do(http.MethodPost, readPath+"?token=good", "application/json", `{}`).Code)
	require.Equal(t, http.StatusBadRequest, do(http.MethodPost, readPath, "application/json", "token=good").Code)
	require.Equal(t, http.StatusUnsupportedMediaType, do(http.MethodPost, readPath, "text/plain", `{"token":"good"}`).Code)
	require.Zero(t, store.calls)
}

func TestChoosingWhatToStop(t *testing.T) {
	_, do := newServer(t, 20)
	for _, step := range []struct{ scope, off, want string }{
		{"asset", "true", state("true", "false")},
		{"asset", "true", state("true", "false")},
		{"organization", "true", state("true", "true")},
		{"asset", "false", state("false", "true")},
		{"organization", "false", state("false", "false")},
	} {
		w := do(http.MethodPost, path, "application/json",
			`{"token":"good","scope":"`+step.scope+`","unsubscribed":`+step.off+`}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.JSONEq(t, step.want, w.Body.String())
	}
}

func TestAnUnclearChoiceChangesNothing(t *testing.T) {
	for name, body := range map[string]string{
		"no scope":       `{"token":"good","unsubscribed":true}`,
		"unknown scope":  `{"token":"good","scope":"everything","unsubscribed":true}`,
		"no on or off":   `{"token":"good","scope":"asset"}`,
		"not JSON":       `token=good`,
		"too large":      `{"token":"` + strings.Repeat("a", 8192) + `","scope":"asset","unsubscribed":true}`,
		"an extra field": `{"token":"good","scope":"asset","unsubscribed":true,"email":"other@x.test"}`,
	} {
		t.Run(name, func(t *testing.T) {
			store, do := newServer(t, 20)
			require.Equal(t, http.StatusBadRequest, do(http.MethodPost, path, "application/json", body).Code)
			require.Zero(t, store.writes)
		})
	}
	t.Run("a form posted from another site", func(t *testing.T) {
		store, do := newServer(t, 20)
		w := do(http.MethodPost, path, "text/plain", `{"token":"good","scope":"asset","unsubscribed":true}`)
		require.Equal(t, http.StatusUnsupportedMediaType, w.Code)
		require.Zero(t, store.writes)
	})
}

func TestMailProviderButtonStopsTheWholeOrg(t *testing.T) {
	store, do := newServer(t, 20)
	for range 2 {
		w := do(http.MethodPost, oneClick+"?token=good", "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click")
		require.Equal(t, http.StatusOK, w.Code)
		require.Empty(t, w.Body.String())
		require.Equal(t, storage.EmailUnsubscribe{Org: true}, store.state)
	}
}

func TestOpeningTheMailProviderAddressGoesToThePage(t *testing.T) {
	store, do := newServer(t, 20)
	w := do(http.MethodGet, oneClick+"?token=good", "", "")
	require.Equal(t, http.StatusSeeOther, w.Code)
	require.Equal(t, "https://app.test/#unsubscribe?token=good", w.Header().Get("Location"))
	require.Zero(t, store.calls)
}

func TestAForgedLinkAndAMissingEmailLookTheSame(t *testing.T) {
	send := map[string]func(do func(string, string, string, string) *httptest.ResponseRecorder, token string) *httptest.ResponseRecorder{
		"open": func(do func(string, string, string, string) *httptest.ResponseRecorder, token string) *httptest.ResponseRecorder {
			return do(http.MethodPost, readPath, "application/json", `{"token":"`+token+`"}`)
		},
		"choose": func(do func(string, string, string, string) *httptest.ResponseRecorder, token string) *httptest.ResponseRecorder {
			return do(http.MethodPost, path, "application/json", `{"token":"`+token+`","scope":"asset","unsubscribed":true}`)
		},
		"one click": func(do func(string, string, string, string) *httptest.ResponseRecorder, token string) *httptest.ResponseRecorder {
			return do(http.MethodPost, oneClick+"?token="+token, "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click")
		},
	}
	for name, call := range send {
		t.Run(name, func(t *testing.T) {
			store, do := newServer(t, 20)
			forged := call(do, "forged")
			require.Equal(t, http.StatusNotFound, forged.Code)
			require.Zero(t, store.calls, "a forged link must not reach the database")
			gone := call(do, "gone")
			require.Equal(t, http.StatusNotFound, gone.Code)
			require.Equal(t, forged.Body.String(), gone.Body.String())
			require.Zero(t, store.writes)
		})
	}
}

// Limited by email, not by caller: one mail provider sends many people's
// one-click requests from the same few addresses.
func TestOneEmailsLinkIsRateLimited(t *testing.T) {
	store, do := newServer(t, 2)
	require.Equal(t, http.StatusOK, do(http.MethodPost, readPath, "application/json", `{"token":"good"}`).Code)
	require.Equal(t, http.StatusOK, do(http.MethodPost, oneClick+"?token=good", "", "").Code)
	before := store.calls
	w := do(http.MethodPost, readPath, "application/json", `{"token":"good"}`)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	require.Equal(t, before, store.calls)
	require.Equal(t, http.StatusNotFound, do(http.MethodPost, readPath, "application/json", `{"token":"gone"}`).Code, "another email has its own limit")
}

func TestAFailureIsReportedWithoutTheAddress(t *testing.T) {
	for _, op := range []string{"find", "read", "write"} {
		t.Run(op, func(t *testing.T) {
			store, do := newServer(t, 20)
			store.failOn = op
			w := do(http.MethodPost, path, "application/json", `{"token":"good","scope":"asset","unsubscribed":true}`)
			require.Equal(t, http.StatusInternalServerError, w.Code)
			require.NotContains(t, w.Body.String(), owner)
		})
	}
	t.Run("the mail provider is told to try again", func(t *testing.T) {
		store, do := newServer(t, 20)
		store.failOn = "write"
		require.Equal(t, http.StatusInternalServerError, do(http.MethodPost, oneClick+"?token=good", "", "").Code)
	})
}

func TestMaskEmail(t *testing.T) {
	for in, want := range map[string]string{
		"olive@x.test": "o***@x.test",
		"a@x.test":     "***@x.test",
		"élan@x.test":  "é***@x.test",
		"not-an-email": "***",
	} {
		require.Equal(t, want, maskEmail(in))
	}
}
