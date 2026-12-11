//go:build integration

package storage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// An operator can never undo a person's own unsubscribe: only the person can.
func TestNotificationSubscriptions_RespectUnsubscribes(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	boat := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-OPT-BOAT").ID
	truck := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-OPT-TRUCK").ID

	newRecipient := func(t *testing.T, req notificationrecipient.CreateRecipientRequest) int {
		t.Helper()
		rec, err := db.Store.CreateNotificationRecipient(ctx, orgID, req)
		require.NoError(t, err)
		return rec.ID
	}
	subscribe := func(t *testing.T, assetID, recipientID int, channel string) (*notificationrecipient.Subscription, error) {
		t.Helper()
		sub, _, err := db.Store.CreateAssetNotificationSubscription(ctx, orgID, assetID, recipientID, channel)
		return sub, err
	}
	listed := func(t *testing.T, assetID, subID int) notificationrecipient.Subscription {
		t.Helper()
		subs, err := db.Store.ListAssetNotificationSubscriptions(ctx, orgID, assetID)
		require.NoError(t, err)
		for _, s := range subs {
			if s.ID == subID {
				return s
			}
		}
		t.Fatalf("subscription %d not listed", subID)
		return notificationrecipient.Subscription{}
	}
	unsubscribe := func(t *testing.T, address string, assetID *int) {
		t.Helper()
		require.NoError(t, db.Store.SetEmailUnsubscribed(ctx, orgID, address, assetID, true))
	}

	t.Run("list flags an asset unsubscribe on that asset only", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "A", Email: strPtr("Asset@opt.test")})
		onBoat, err := subscribe(t, boat, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err)
		onTruck, err := subscribe(t, truck, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err)
		require.False(t, listed(t, boat, onBoat.ID).Unsubscribed)

		unsubscribe(t, "asset@OPT.test", &boat)
		require.True(t, listed(t, boat, onBoat.ID).Unsubscribed, "matched case-insensitively")
		require.False(t, listed(t, truck, onTruck.ID).Unsubscribed)
	})

	t.Run("list flags an org-wide unsubscribe, never on sms", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "B", Email: strPtr("org@opt.test"), Phone: strPtr("+15550199")})
		email, err := subscribe(t, truck, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err)
		sms, err := subscribe(t, truck, id, notificationrecipient.ChannelSMS)
		require.NoError(t, err)

		unsubscribe(t, "org@opt.test", nil)
		require.True(t, listed(t, truck, email.ID).Unsubscribed)
		require.False(t, listed(t, truck, sms.ID).Unsubscribed)
	})

	t.Run("a bounce is not an unsubscribe", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "C", Email: strPtr("bounce@opt.test")})
		// Subscribed first: an address that already bounced is refused.
		sub, err := subscribe(t, boat, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err)
		_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.notification_suppressions (org_id, channel, address, reason)
			VALUES ($1, 'email', 'bounce@opt.test', 'email_bounce')`, orgID)
		require.NoError(t, err)
		require.False(t, listed(t, boat, sub.ID).Unsubscribed)
	})

	t.Run("subscribing an unsubscribed address is refused", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "D", Email: strPtr("new@opt.test"), Phone: strPtr("+15550198")})
		unsubscribe(t, "new@opt.test", &boat)

		_, err := subscribe(t, boat, id, notificationrecipient.ChannelEmail)
		require.ErrorIs(t, err, storage.ErrRecipientUnsubscribed)
		subs, err := db.Store.ListAssetNotificationSubscriptions(ctx, orgID, boat)
		require.NoError(t, err)
		for _, s := range subs {
			require.NotEqual(t, id, s.RecipientID, "nothing was created")
		}

		_, err = subscribe(t, truck, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err, "another asset is still allowed")
		_, err = subscribe(t, boat, id, notificationrecipient.ChannelSMS)
		require.NoError(t, err, "sms is not covered by an email unsubscribe")
	})

	t.Run("turning back on or switching to email is refused, turning off is not", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "E", Email: strPtr("back@opt.test"), Phone: strPtr("+15550197")})
		email, err := subscribe(t, boat, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err)
		sms, err := subscribe(t, truck, id, notificationrecipient.ChannelSMS)
		require.NoError(t, err)
		unsubscribe(t, "back@opt.test", nil)

		off, err := db.Store.UpdateAssetNotificationSubscription(ctx, orgID, boat, email.ID, notificationrecipient.UpdateSubscriptionRequest{IsActive: boolPtr(false)})
		require.NoError(t, err)
		require.False(t, off.IsActive)

		_, err = db.Store.UpdateAssetNotificationSubscription(ctx, orgID, boat, email.ID, notificationrecipient.UpdateSubscriptionRequest{IsActive: boolPtr(true)})
		require.ErrorIs(t, err, storage.ErrRecipientUnsubscribed)
		require.False(t, listed(t, boat, email.ID).IsActive, "still off")

		_, err = db.Store.UpdateAssetNotificationSubscription(ctx, orgID, truck, sms.ID, notificationrecipient.UpdateSubscriptionRequest{Channel: strPtr(notificationrecipient.ChannelEmail)})
		require.ErrorIs(t, err, storage.ErrRecipientUnsubscribed)
		require.Equal(t, notificationrecipient.ChannelSMS, listed(t, truck, sms.ID).Channel, "still sms")
	})

	t.Run("changing the contact's address does not get around it", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "F", Email: strPtr("first@opt.test")})
		unsubscribe(t, "first@opt.test", &boat)

		_, err := db.Store.UpdateNotificationRecipient(ctx, orgID, id, notificationrecipient.UpdateRecipientRequest{Email: strPtr("second@opt.test")})
		require.NoError(t, err)
		sub, err := subscribe(t, boat, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err, "a different address has not opted out")
		require.False(t, listed(t, boat, sub.ID).Unsubscribed)

		_, err = db.Store.UpdateNotificationRecipient(ctx, orgID, id, notificationrecipient.UpdateRecipientRequest{Email: strPtr("FIRST@opt.test")})
		require.NoError(t, err)
		require.True(t, listed(t, boat, sub.ID).Unsubscribed, "the opt-out follows the address back")
		suppressed, err := db.Store.IsSuppressed(ctx, orgID, "email", "FIRST@opt.test", boat)
		require.NoError(t, err)
		require.True(t, suppressed, "and sending still skips it")

		_, err = db.Store.UpdateAssetNotificationSubscription(ctx, orgID, boat, sub.ID, notificationrecipient.UpdateSubscriptionRequest{IsActive: boolPtr(false)})
		require.NoError(t, err)
		_, err = db.Store.UpdateAssetNotificationSubscription(ctx, orgID, boat, sub.ID, notificationrecipient.UpdateSubscriptionRequest{IsActive: boolPtr(true)})
		require.ErrorIs(t, err, storage.ErrRecipientUnsubscribed)
	})

	t.Run("deleting and re-creating the contact does not get around it", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "G", Email: strPtr("again@opt.test")})
		unsubscribe(t, "again@opt.test", nil)
		ok, err := db.Store.DeleteNotificationRecipient(ctx, orgID, id)
		require.NoError(t, err)
		require.True(t, ok)

		again := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "G again", Email: strPtr("Again@opt.test")})
		_, err = subscribe(t, boat, again, notificationrecipient.ChannelEmail)
		require.ErrorIs(t, err, storage.ErrRecipientUnsubscribed)
	})

	t.Run("the person turning it back on lifts the block", func(t *testing.T) {
		id := newRecipient(t, notificationrecipient.CreateRecipientRequest{Name: "H", Email: strPtr("undo@opt.test")})
		unsubscribe(t, "undo@opt.test", &boat)
		require.NoError(t, db.Store.SetEmailUnsubscribed(ctx, orgID, "undo@opt.test", &boat, false))
		sub, err := subscribe(t, boat, id, notificationrecipient.ChannelEmail)
		require.NoError(t, err)
		require.False(t, listed(t, boat, sub.ID).Unsubscribed)
	})
}
