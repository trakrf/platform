//go:build integration

package notificationrecipients_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

// newRouter signs in as user 1, an admin of the org it returns.
const inboxCaller = 1

// doAs sends a request as userID with orgID as the session's current org.
// Every POST carries the JSON content type the session routes require.
func doAs(t *testing.T, r http.Handler, userID, orgID int, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if method == http.MethodPost {
		body = strings.NewReader(`{}`)
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	claims := &jwt.Claims{UserID: userID, Email: fmt.Sprintf("user%d@t.com", userID), CurrentOrgID: &orgID}
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserClaimsKey, claims))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// addInboxUser creates a user, a member of each org given, and returns its id.
func addInboxUser(t *testing.T, db *testutil.TestDB, email string, orgIDs ...int) int {
	t.Helper()
	ctx := context.Background()
	var id int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.users (email, name, password_hash) VALUES ($1, $1, 'stub') RETURNING id`, email).Scan(&id))
	for _, orgID := range orgIDs {
		_, err := db.AdminPool.Exec(ctx,
			`INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'viewer')`, orgID, id)
		require.NoError(t, err)
	}
	return id
}

// seedInboxAlert writes a delivered in-app alert for userID on a new alarm
// event for assetID, delivered at sentAt, and returns its public id.
func seedInboxAlert(t *testing.T, db *testutil.TestDB, orgID, userID, assetID int, key string, sentAt time.Time) int64 {
	t.Helper()
	ctx := context.Background()
	eventID := testutil.CreateTestNotificationEvent(t, db, orgID, assetID, key)
	var id int64
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		id, _, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: key,
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			EventID:    &eventID,
			AssetID:    &assetID,
			UserID:     &userID,
			Payload:    []byte(`{"title":"Blue RV left the yard","body":"Seen at Gate A"}`),
		})
		return err
	}))
	require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, id, notificationdelivery.StateDelivered, nil, nil))
	_, err := db.AdminPool.Exec(ctx, `UPDATE trakrf.notification_deliveries SET finalized_at = $1 WHERE id = $2`, sentAt, id)
	require.NoError(t, err)
	var publicID int64
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT public_id FROM trakrf.notification_deliveries WHERE id = $1`, id).Scan(&publicID))
	return publicID
}

func inboxViewPath(id int64) string {
	return "/api/v1/notification-inbox/" + strconv.FormatInt(id, 10) + "/view"
}

type inboxResponse struct {
	Data []struct {
		ID       int64   `json:"id"`
		ViewedAt *string `json:"viewed_at"`
	} `json:"data"`
	Pagination struct {
		Total int `json:"total"`
	} `json:"pagination"`
	UnreadCount int `json:"unread_count"`
}

func getInbox(t *testing.T, r http.Handler, userID, orgID int) inboxResponse {
	t.Helper()
	rec := doAs(t, r, userID, orgID, http.MethodGet, "/api/v1/notification-inbox")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out inboxResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func TestNotificationInbox_EnvelopeAndUnreadCount(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "INBOX-H-1")
	sent := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	id := seedInboxAlert(t, db, orgID, inboxCaller, a.ID, "inbox-h-1", sent)

	rec := doAs(t, r, inboxCaller, orgID, http.MethodGet, "/api/v1/notification-inbox?page=1&per_page=5")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.JSONEq(t, fmt.Sprintf(`{
		"data": [{"id": %d, "asset_id": %d, "asset_name": %q, "type": "alarm",
			"title": "Blue RV left the yard", "body": "Seen at Gate A",
			"sent_at": "2026-12-01T09:00:00Z", "viewed_at": null}],
		"pagination": {"page": 1, "per_page": 5, "total": 1},
		"unread_count": 1}`, id, a.ID, a.Name), rec.Body.String())

	rec = doAs(t, r, inboxCaller, orgID, http.MethodGet, "/api/v1/notification-inbox?page=3")
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"data":[],"pagination":{"page":3,"per_page":20,"total":1},"unread_count":1}`, rec.Body.String())
}

func TestNotificationInbox_ViewThenViewAll(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "INBOX-H-2")
	now := time.Now().UTC()
	first := seedInboxAlert(t, db, orgID, inboxCaller, a.ID, "inbox-h-2a", now.Add(-2*time.Minute))
	seedInboxAlert(t, db, orgID, inboxCaller, a.ID, "inbox-h-2b", now.Add(-time.Minute))
	require.Equal(t, 2, getInbox(t, r, inboxCaller, orgID).UnreadCount)

	require.Equal(t, http.StatusNoContent, doAs(t, r, inboxCaller, orgID, http.MethodPost, inboxViewPath(first)).Code)
	require.Equal(t, http.StatusNoContent, doAs(t, r, inboxCaller, orgID, http.MethodPost, inboxViewPath(first)).Code,
		"viewing twice is not an error")
	got := getInbox(t, r, inboxCaller, orgID)
	require.Equal(t, 1, got.UnreadCount)
	require.Equal(t, first, got.Data[1].ID)
	require.NotNil(t, got.Data[1].ViewedAt)

	rec := doAs(t, r, inboxCaller, orgID, http.MethodPost, "/api/v1/notification-inbox/view-all")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Empty(t, rec.Body.String())
	require.Zero(t, getInbox(t, r, inboxCaller, orgID).UnreadCount)
	require.Equal(t, http.StatusNoContent, doAs(t, r, inboxCaller, orgID, http.MethodPost, "/api/v1/notification-inbox/view-all").Code)
}

func TestNotificationInbox_OtherMembersRowIs404(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "INBOX-H-3")
	other := addInboxUser(t, db, "inbox-other@t.com", orgID)
	theirs := seedInboxAlert(t, db, orgID, other, a.ID, "inbox-h-3", time.Now())

	require.Equal(t, http.StatusNotFound, doAs(t, r, inboxCaller, orgID, http.MethodPost, inboxViewPath(theirs)).Code)
	require.Empty(t, getInbox(t, r, inboxCaller, orgID).Data)
	require.Equal(t, http.StatusNoContent, doAs(t, r, inboxCaller, orgID, http.MethodPost, "/api/v1/notification-inbox/view-all").Code)
	require.Equal(t, 1, getInbox(t, r, other, orgID).UnreadCount, "another member's alert stays unread")
}

func TestNotificationInbox_OtherOrgsRowIs404(t *testing.T) {
	r, db, orgA := newRouter(t)
	var orgB int
	require.NoError(t, db.AdminPool.QueryRow(context.Background(),
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Inbox B', 'inbox-b', true) RETURNING id`).Scan(&orgB))
	_, err := db.AdminPool.Exec(context.Background(),
		`INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'viewer')`, orgB, inboxCaller)
	require.NoError(t, err)
	assetB := testutil.CreateTestAsset(t, db.AdminPool, orgB, "INBOX-H-4")
	inB := seedInboxAlert(t, db, orgB, inboxCaller, assetB.ID, "inbox-h-4", time.Now())

	require.Empty(t, getInbox(t, r, inboxCaller, orgA).Data, "org B alerts are not in the org A inbox")
	require.Equal(t, http.StatusNotFound, doAs(t, r, inboxCaller, orgA, http.MethodPost, inboxViewPath(inB)).Code)
	got := getInbox(t, r, inboxCaller, orgB)
	require.Equal(t, 1, got.UnreadCount)
	require.Equal(t, inB, got.Data[0].ID)
}

func TestNotificationInbox_NonMemberIsForbidden(t *testing.T) {
	r, db, orgID := newRouter(t)
	outsider := addInboxUser(t, db, "inbox-outsider@t.com")
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notification-inbox"},
		{http.MethodPost, "/api/v1/notification-inbox/view-all"},
		{http.MethodPost, inboxViewPath(123)},
	} {
		rec := doAs(t, r, outsider, orgID, c.method, c.path)
		require.Equal(t, http.StatusForbidden, rec.Code, "%s %s: %s", c.method, c.path, rec.Body.String())
	}
}

func TestNotificationInbox_RejectsBadQuery(t *testing.T) {
	r, _, orgID := newRouter(t)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notification-inbox?per_page=0"},
		{http.MethodGet, "/api/v1/notification-inbox?per_page=101"},
		{http.MethodGet, "/api/v1/notification-inbox?limit=5"},
		{http.MethodPost, "/api/v1/notification-inbox/abc/view"},
		{http.MethodPost, inboxViewPath(123) + "?x=1"},
		{http.MethodPost, "/api/v1/notification-inbox/view-all?x=1"},
	} {
		rec := doAs(t, r, inboxCaller, orgID, c.method, c.path)
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s %s: %s", c.method, c.path, rec.Body.String())
	}
}
