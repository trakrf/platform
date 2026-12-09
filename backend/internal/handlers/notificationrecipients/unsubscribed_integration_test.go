//go:build integration

package notificationrecipients_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/testutil"
)

const unsubscribedDetail = "This person unsubscribed from these alerts. Only they can turn them back on."

type errorBody struct {
	Error struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	} `json:"error"`
}

func requireUnsubscribedConflict(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusConflict, rec.Code)
	var e errorBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
	require.Equal(t, unsubscribedDetail, e.Error.Detail)
}

func TestNotificationSubscriptions_UnsubscribedPerson(t *testing.T) {
	r, db, orgID := newRouter(t)
	ctx := context.Background()
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-H-UNSUB")
	path := "/api/v1/assets/" + strconv.Itoa(a.ID) + "/notification-subscriptions"

	emailID := createRecipient(t, r, orgID, map[string]any{"name": "U", "email": "unsub@acme.test", "phone": "+15550160"})
	rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": emailID})
	require.Equal(t, http.StatusCreated, rec.Code)
	var emailSub subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &emailSub))
	rec = do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": emailID, "channel": "sms"})
	require.Equal(t, http.StatusCreated, rec.Code)
	var smsSub subscriptionBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &smsSub))

	require.NoError(t, db.Store.SetEmailUnsubscribed(ctx, orgID, "Unsub@acme.test", &a.ID, true))

	t.Run("list reports it on email only", func(t *testing.T) {
		rec := do(t, r, orgID, http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var list struct {
			Data []struct {
				ID           int  `json:"id"`
				Unsubscribed bool `json:"unsubscribed"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
		got := map[int]bool{}
		for _, s := range list.Data {
			got[s.ID] = s.Unsubscribed
		}
		require.Equal(t, map[int]bool{emailSub.Data.ID: true, smsSub.Data.ID: false}, got)
	})

	t.Run("turning off is allowed, back on is 409", func(t *testing.T) {
		subPath := path + "/" + strconv.Itoa(emailSub.Data.ID)
		require.Equal(t, http.StatusOK, do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": false}).Code)
		rec := do(t, r, orgID, http.MethodPatch, subPath, map[string]any{"is_active": true})
		requireUnsubscribedConflict(t, rec)
	})

	t.Run("re-subscribing by email is 409", func(t *testing.T) {
		rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": emailID})
		requireUnsubscribedConflict(t, rec)
	})

	t.Run("switching sms to email is 409", func(t *testing.T) {
		rec := do(t, r, orgID, http.MethodPatch, path+"/"+strconv.Itoa(smsSub.Data.ID), map[string]any{"channel": "email"})
		// The email row on this asset already exists, but the opt-out is checked first.
		requireUnsubscribedConflict(t, rec)
	})

	t.Run("a re-created contact is still 409", func(t *testing.T) {
		require.Equal(t, http.StatusNoContent, do(t, r, orgID, http.MethodDelete, "/api/v1/notification-recipients/"+strconv.Itoa(emailID), nil).Code)
		again := createRecipient(t, r, orgID, map[string]any{"name": "U again", "email": "UNSUB@acme.test"})
		rec := do(t, r, orgID, http.MethodPost, path, map[string]any{"recipient_id": again})
		requireUnsubscribedConflict(t, rec)
	})
}
