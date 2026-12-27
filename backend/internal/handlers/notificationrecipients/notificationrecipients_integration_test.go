//go:build integration

package notificationrecipients_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/handlers/notificationrecipients"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

func passThrough(next http.Handler) http.Handler { return next }

func withOrg(req *http.Request, orgID int) *http.Request {
	claims := &jwt.Claims{UserID: 1, Email: "tra1275@t.com", CurrentOrgID: &orgID}
	return req.WithContext(context.WithValue(req.Context(), middleware.UserClaimsKey, claims))
}

func newRouter(t *testing.T) (*chi.Mux, *testutil.TestDB, int) {
	t.Helper()
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	// The user withOrg signs in as. A trigger picks the id on insert.
	_, err := db.AdminPool.Exec(context.Background(),
		`INSERT INTO trakrf.users (name, email, password_hash) VALUES ('Member', 'tra1275@t.com', 'stub')`)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(context.Background(), `UPDATE trakrf.users SET id = 1 WHERE email = 'tra1275@t.com'`)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(context.Background(),
		`INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, 1, 'admin')`, orgID)
	require.NoError(t, err)
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	notificationrecipients.NewHandler(db.Store, "US").RegisterRoutes(r, passThrough)
	return r, db, orgID
}

func do(t *testing.T, r http.Handler, orgID int, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, withOrg(req, orgID))
	return rec
}

func TestNotificationRecipients_RequiresContact(t *testing.T) {
	r, _, orgID := newRouter(t)
	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "No contact"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestNotificationRecipients_DuplicateContactReturnsConflict(t *testing.T) {
	r, _, orgID := newRouter(t)
	body := map[string]any{"name": "A", "email": "dup@acme.test"}
	require.Equal(t, http.StatusCreated, do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", body).Code)
	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "B", "email": "dup@acme.test"})
	require.Equal(t, http.StatusConflict, rec.Code)
}

func TestNotificationSubscriptions_ChannelDefaultsToEmail(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-DEFAULT")

	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "P", "email": "p@acme.test"})
	require.Equal(t, http.StatusCreated, rec.Code)
	var created struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	rec = do(t, r, orgID, http.MethodPost, "/api/v1/assets/"+strconv.Itoa(a.ID)+"/notification-subscriptions",
		map[string]any{"recipient_id": created.Data.ID})
	require.Equal(t, http.StatusCreated, rec.Code)
	var sub struct {
		Data struct {
			Channel string `json:"channel"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sub))
	require.Equal(t, "email", sub.Data.Channel)
}

func TestNotificationSubscriptions_SmsWithoutPhoneIsBadRequest(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-SMS")

	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "E", "email": "e@acme.test"})
	var created struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	rec = do(t, r, orgID, http.MethodPost, "/api/v1/assets/"+strconv.Itoa(a.ID)+"/notification-subscriptions",
		map[string]any{"recipient_id": created.Data.ID, "channel": "sms"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestNotificationSubscriptions_ZeroSubscribersListsEmpty(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-ZERO")

	rec := do(t, r, orgID, http.MethodGet, "/api/v1/assets/"+strconv.Itoa(a.ID)+"/notification-subscriptions", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var list struct {
		Data []any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.NotNil(t, list.Data)
	require.Empty(t, list.Data)
}

func TestNotificationRecipients_CrossOrgReturnsNotFound(t *testing.T) {
	r, db, orgA := newRouter(t)
	var orgB int
	require.NoError(t, db.AdminPool.QueryRow(context.Background(),
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Org B Recipients', 'test-org-b-recipients', true)
		 ON CONFLICT (identifier) DO UPDATE SET name = EXCLUDED.name RETURNING id`).Scan(&orgB))

	rec := do(t, r, orgA, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "A", "email": "a-only@acme.test"})
	var created struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	rec = do(t, r, orgB, http.MethodGet, "/api/v1/notification-recipients/"+strconv.Itoa(created.Data.ID), nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func createRecipient(t *testing.T, r http.Handler, orgID int, body map[string]any) int {
	t.Helper()
	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", body)
	require.Equal(t, http.StatusCreated, rec.Code)
	var created struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	return created.Data.ID
}

type subscriptionBody struct {
	Data struct {
		ID       int    `json:"id"`
		Channel  string `json:"channel"`
		IsActive bool   `json:"is_active"`
	} `json:"data"`
}

func TestNotificationSubscriptions_RepeatSubscribeReturnsExisting(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-REPEAT")
	recipientID := createRecipient(t, r, orgID, map[string]any{"name": "R", "email": "repeat@acme.test"})
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"

	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusCreated, rec.Code)
	var first subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &first))

	rec = do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusOK, rec.Code)
	var again subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &again))
	require.Equal(t, first.Data.ID, again.Data.ID)
}

func TestNotificationSubscriptions_PatchSwitchesOffAndDeleteIsNotAllowed(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-PATCH")
	recipientID := createRecipient(t, r, orgID, map[string]any{"name": "P", "email": "patch@acme.test"})
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"

	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusCreated, rec.Code)
	var sub subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sub))
	subPath := path + "/" + strconv.Itoa(sub.Data.ID)

	rec = do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": false})
	require.Equal(t, http.StatusOK, rec.Code)
	var off subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &off))
	require.False(t, off.Data.IsActive)

	require.Equal(t, http.StatusMethodNotAllowed, do(t, r, orgID, http.MethodDelete, subPath, nil).Code)

	rec = do(t, r, orgID, http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var list struct {
		Data []struct {
			IsActive bool `json:"is_active"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Data, 1, "a switched-off subscription is still listed")
	require.False(t, list.Data[0].IsActive)
}

func TestNotificationSubscriptions_PatchSmsWithoutPhoneIsBadRequest(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-PSMS")
	recipientID := createRecipient(t, r, orgID, map[string]any{"name": "E", "email": "psms@acme.test"})
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"

	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	var sub subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sub))

	rec = do(t, r, orgID, http.MethodPatch, path+"/"+strconv.Itoa(sub.Data.ID), map[string]any{"channel": "sms"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, http.StatusNotFound, do(t, r, orgID, http.MethodPatch, path+"/"+strconv.Itoa(sub.Data.ID+1_000_000), map[string]any{"is_active": false}).Code)
}

func TestNotificationRecipients_PhoneStoredAsE164(t *testing.T) {
	r, _, orgID := newRouter(t)
	id := createRecipient(t, r, orgID, map[string]any{"name": "Fmt", "phone": "(555) 123-4567"})

	rec := do(t, r, orgID, http.MethodGet, "/api/v1/notification-recipients/"+strconv.Itoa(id), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var got struct {
		Data struct {
			Phone string `json:"phone"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "+15551234567", got.Data.Phone)

	rec = do(t, r, orgID, http.MethodPatch, "/api/v1/notification-recipients/"+strconv.Itoa(id), map[string]any{"phone": "+44 20 7946 0958"})
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "+442079460958", got.Data.Phone)
}

func TestNotificationRecipients_InvalidPhoneIsBadRequest(t *testing.T) {
	r, _, orgID := newRouter(t)
	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "Bad", "phone": "call me"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "E.164")
	require.NotContains(t, rec.Body.String(), "call me", "the submitted number is not echoed back")

	id := createRecipient(t, r, orgID, map[string]any{"name": "Good", "phone": "+15551230001"})
	rec = do(t, r, orgID, http.MethodPatch, "/api/v1/notification-recipients/"+strconv.Itoa(id), map[string]any{"phone": "123"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestNotificationRecipients_ReformattedPhoneIsConflict(t *testing.T) {
	r, _, orgID := newRouter(t)
	createRecipient(t, r, orgID, map[string]any{"name": "A", "phone": "+1 555 123 0002"})
	rec := do(t, r, orgID, http.MethodPost, "/api/v1/notification-recipients", map[string]any{"name": "B", "phone": "555.123.0002"})
	require.Equal(t, http.StatusConflict, rec.Code)
}

// A session from before a password change, or one of a removed member, must not
// sign anyone up for alerts.
func TestNotificationRecipients_RefusesAStaleSessionOrRemovedMember(t *testing.T) {
	r, db, orgID := newRouter(t)
	exec := func(sql string) {
		t.Helper()
		_, err := db.AdminPool.Exec(context.Background(), sql)
		require.NoError(t, err)
	}
	exec(`UPDATE trakrf.users SET password_changed_at = NOW() WHERE id = 1`)

	call := func(method, path string, issuedAt time.Time) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{"name":"Thief","email":"thief@example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		claims := &jwt.Claims{UserID: 1, CurrentOrgID: &orgID, IssuedAtMicros: issuedAt.UnixMicro()}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), middleware.UserClaimsKey, claims)))
		return rec.Code
	}
	stale, current := time.Now().Add(-time.Hour), time.Now().Add(time.Minute)
	refused := func(want int, issuedAt time.Time) {
		t.Helper()
		for _, rt := range [][2]string{
			{http.MethodPost, "/api/v1/notification-recipients"},
			{http.MethodPatch, "/api/v1/notification-recipients/1"},
			{http.MethodDelete, "/api/v1/notification-recipients/1"},
			{http.MethodPost, "/api/v1/assets/1/notification-subscriptions"},
			{http.MethodPatch, "/api/v1/assets/1/notification-subscriptions/1"},
		} {
			require.Equal(t, want, call(rt[0], rt[1], issuedAt), rt)
		}
	}
	refused(http.StatusUnauthorized, stale)
	require.Equal(t, http.StatusCreated, call(http.MethodPost, "/api/v1/notification-recipients", current))

	exec(`UPDATE trakrf.org_users SET deleted_at = NOW() WHERE user_id = 1`)
	refused(http.StatusForbidden, current)
}
