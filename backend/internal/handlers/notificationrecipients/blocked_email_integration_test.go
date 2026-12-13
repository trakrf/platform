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

// Opt-outs and blocks leave a subscription switched on, so a repeat subscribe
// must still return it unchanged. Only creating one or switching it back on is
// refused.
func TestNotificationSubscriptions_RepeatSubscribeOfABlockedAddressReturnsExisting(t *testing.T) {
	r, db, orgID := newRouter(t)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-REPEAT")
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"
	block := map[string]func(address string){
		"bounced":    func(address string) { blockAddress(t, db, orgID, address, "email_bounce") },
		"complained": func(address string) { blockAddress(t, db, orgID, address, "email_complaint") },
		"unsubscribed": func(address string) {
			require.NoError(t, db.Store.SetEmailUnsubscribed(context.Background(), orgID, address, &a.ID, true))
		},
	}
	for name, apply := range block {
		t.Run(name, func(t *testing.T) {
			address := name + "-repeat@acme.test"
			recipientID := createRecipient(t, r, orgID, map[string]any{"name": name, "email": address})
			body := map[string]any{"recipient_id": recipientID}
			rec := do(t, r, orgID, http.MethodPost, path, body)
			require.Equal(t, http.StatusCreated, rec.Code)
			var first, again subscriptionBody
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &first))
			apply(address)

			rec = do(t, r, orgID, http.MethodPost, path, body)
			require.Equal(t, http.StatusOK, rec.Code)
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &again))
			require.Equal(t, first.Data.ID, again.Data.ID)

			subPath := path + "/" + strconv.Itoa(first.Data.ID)
			require.Equal(t, http.StatusOK, do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": false}).Code)
			require.Equal(t, http.StatusConflict, do(t, r, orgID, http.MethodPost, path, body).Code, "switching back on is refused")
		})
	}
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

// TestNotificationRecipients_ShowBlockedEmail: the contact list and a single
// contact say when their email address bounced or complained, so the screen
// can ask for the address to be checked. It follows the address.
func TestNotificationRecipients_ShowBlockedEmail(t *testing.T) {
	r, db, orgID := newRouter(t)
	bounced := createRecipient(t, r, orgID, map[string]any{"name": "B", "email": "bounced@acme.test"})
	spam := createRecipient(t, r, orgID, map[string]any{"name": "S", "email": "spam@acme.test"})
	fine := createRecipient(t, r, orgID, map[string]any{"name": "F", "email": "fine@acme.test"})
	smsOnly := createRecipient(t, r, orgID, map[string]any{"name": "P", "phone": "+15551234567"})
	blockAddress(t, db, orgID, "BOUNCED@acme.test", "email_bounce")
	blockAddress(t, db, orgID, "spam@acme.test", "email_complaint")
	blockAddress(t, db, orgID, "fine@acme.test", "manual")

	type contact struct {
		ID           int     `json:"id"`
		EmailBlocked *string `json:"email_blocked"`
	}
	rec := do(t, r, orgID, http.MethodGet, "/api/v1/notification-recipients", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var list struct {
		Data []contact `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	got := map[int]*string{}
	for _, c := range list.Data {
		got[c.ID] = c.EmailBlocked
	}
	require.Len(t, got, 4)
	require.NotNil(t, got[bounced])
	require.Equal(t, "bounced", *got[bounced])
	require.NotNil(t, got[spam])
	require.Equal(t, "complained", *got[spam])
	require.Nil(t, got[fine], "only bounces and complaints count")
	require.Nil(t, got[smsOnly])

	rec = do(t, r, orgID, http.MethodGet, "/api/v1/notification-recipients/"+strconv.Itoa(bounced), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var one struct {
		Data contact `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &one))
	require.NotNil(t, one.Data.EmailBlocked)
	require.Equal(t, "bounced", *one.Data.EmailBlocked)

	// Correcting the address clears it.
	rec = do(t, r, orgID, http.MethodPatch, "/api/v1/notification-recipients/"+strconv.Itoa(bounced), map[string]any{"email": "fixed@acme.test"})
	require.Equal(t, http.StatusOK, rec.Code)
	rec = do(t, r, orgID, http.MethodGet, "/api/v1/notification-recipients/"+strconv.Itoa(bounced), nil)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &one))
	require.Nil(t, one.Data.EmailBlocked)
}
