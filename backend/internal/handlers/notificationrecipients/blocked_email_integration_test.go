//go:build integration

package notificationrecipients_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// blockAddress records that email to address bounced or was marked as spam,
// as the Resend callback handling does.
func blockAddress(t *testing.T, db *testutil.TestDB, orgID int, address, reason string) {
	t.Helper()
	_, err := db.AdminPool.Exec(context.Background(),
		`INSERT INTO trakrf.notification_suppressions (org_id, channel, address, reason) VALUES ($1, 'email', $2, $3)`,
		orgID, address, reason)
	require.NoError(t, err)
}

func conflictDetail(t *testing.T, body []byte) string {
	t.Helper()
	var resp struct {
		Error struct {
			Detail string `json:"detail"`
			Status int    `json:"status"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(body, &resp))
	require.Equal(t, http.StatusConflict, resp.Error.Status)
	return resp.Error.Detail
}

func TestNotificationSubscriptions_BouncedAddressIsRefused(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-BOUNCED")
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"
	recipientID := createRecipient(t, r, orgID, map[string]any{"name": "B", "email": "bounced@acme.test", "phone": "+15551234567"})
	blockAddress(t, db, orgID, "Bounced@acme.test", "email_bounce")

	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, "Email to this address bounced. Check the address, or use a different one.", conflictDetail(t, rec.Body.Bytes()))
	require.NotContains(t, rec.Body.String(), "bounced@acme.test", "the address is not echoed")

	rec = do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID, "channel": "sms"})
	require.Equal(t, http.StatusCreated, rec.Code, "a bounced email does not block SMS")

	// Correcting the address fixes it: blocks are per address.
	rec = do(t, r, orgID, http.MethodPatch, "/api/v1/notification-recipients/"+strconv.Itoa(recipientID), map[string]any{"email": "fixed@acme.test"})
	require.Equal(t, http.StatusOK, rec.Code)
	rec = do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusCreated, rec.Code)
}

func TestNotificationSubscriptions_SpamComplaintIsRefused(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-SPAM")
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"
	recipientID := createRecipient(t, r, orgID, map[string]any{"name": "S", "email": "spam@acme.test"})
	blockAddress(t, db, orgID, "spam@acme.test", "email_complaint")

	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, "This address marked an alert email as spam, so alert emails cannot be sent to it.", conflictDetail(t, rec.Body.Bytes()))
}

func TestNotificationSubscriptions_TurningBackOnABouncedAddressIsRefused(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-REON")
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"
	recipientID := createRecipient(t, r, orgID, map[string]any{"name": "O", "email": "reon@acme.test"})
	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": recipientID})
	require.Equal(t, http.StatusCreated, rec.Code)
	var sub subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sub))
	subPath := path + "/" + strconv.Itoa(sub.Data.ID)
	require.Equal(t, http.StatusOK, do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": false}).Code)

	blockAddress(t, db, orgID, "reon@acme.test", "email_bounce")
	rec = do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": true})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, conflictDetail(t, rec.Body.Bytes()), "bounced")
	require.Equal(t, http.StatusOK, do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": false}).Code,
		"switching off always succeeds")

	// A cleared block no longer refuses.
	_, err := db.AdminPool.Exec(context.Background(), `UPDATE trakrf.notification_suppressions SET cleared_at = now() WHERE org_id = $1`, orgID)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": true}).Code)
}
