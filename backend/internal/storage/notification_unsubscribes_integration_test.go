//go:build integration

package storage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
)

func TestEmailUnsubscribe(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	var otherOrg int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Other Co', 'other-co', true) RETURNING id`,
	).Scan(&otherOrg))
	boat := testutil.CreateTestAsset(t, db.AdminPool, orgID, "boat").ID
	truck := testutil.CreateTestAsset(t, db.AdminPool, orgID, "truck").ID

	set := func(t *testing.T, address string, assetID *int, off bool) {
		t.Helper()
		require.NoError(t, db.Store.SetEmailUnsubscribed(ctx, orgID, address, assetID, off))
	}
	get := func(t *testing.T, org int, address string, assetID int) storage.EmailUnsubscribe {
		t.Helper()
		got, err := db.Store.GetEmailUnsubscribe(ctx, org, address, assetID)
		require.NoError(t, err)
		return got
	}
	suppressed := func(t *testing.T, org int, ch notificationdelivery.Channel, address string) bool {
		t.Helper()
		got, err := db.Store.IsSuppressed(ctx, org, ch, address, truck)
		require.NoError(t, err)
		return got
	}

	t.Run("one asset leaves the others alone", func(t *testing.T) {
		set(t, "One@x.test", &boat, true)
		require.Equal(t, storage.EmailUnsubscribe{Asset: true}, get(t, orgID, "one@x.test", boat))
		require.Equal(t, storage.EmailUnsubscribe{}, get(t, orgID, "one@x.test", truck))
		require.False(t, suppressed(t, orgID, notificationdelivery.ChannelEmail, "one@x.test"),
			"a single-asset opt-out must not cover another asset")
		covered, err := db.Store.IsSuppressed(ctx, orgID, notificationdelivery.ChannelEmail, "one@x.test", boat)
		require.NoError(t, err)
		require.True(t, covered)
	})

	t.Run("org-wide stops that org's email only", func(t *testing.T) {
		set(t, "all@x.test", nil, true)
		require.Equal(t, storage.EmailUnsubscribe{Org: true}, get(t, orgID, "ALL@x.test", truck))
		require.True(t, suppressed(t, orgID, notificationdelivery.ChannelEmail, "all@x.test"))
		require.False(t, suppressed(t, orgID, notificationdelivery.ChannelSMS, "all@x.test"))
		require.False(t, suppressed(t, otherOrg, notificationdelivery.ChannelEmail, "all@x.test"))
	})

	t.Run("repeating a choice is safe and one undo reverses it", func(t *testing.T) {
		for range 2 {
			set(t, "twice@x.test", &boat, true)
			set(t, "twice@x.test", nil, true)
		}
		set(t, "twice@x.test", nil, false)
		require.Equal(t, storage.EmailUnsubscribe{Asset: true}, get(t, orgID, "twice@x.test", boat),
			"undoing the org-wide choice must keep the single-asset one")
		for range 2 {
			set(t, "Twice@X.test", &boat, false)
		}
		require.Equal(t, storage.EmailUnsubscribe{}, get(t, orgID, "twice@x.test", boat))
	})

	t.Run("a person cannot lift a block they did not set", func(t *testing.T) {
		seedSuppression(t, db, orgID, notificationdelivery.ChannelEmail, "blocked@x.test", false)
		set(t, "blocked@x.test", nil, true)
		set(t, "blocked@x.test", nil, false)
		require.Equal(t, storage.EmailUnsubscribe{}, get(t, orgID, "blocked@x.test", boat))
		require.True(t, suppressed(t, orgID, notificationdelivery.ChannelEmail, "blocked@x.test"))
	})
}

// The address is PII, so a failed call must not carry it in its error text.
func TestEmailUnsubscribe_ErrorsOmitAddress(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := db.Store.SetEmailUnsubscribed(ctx, orgID, "secret@x.test", nil, true)
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), "secret@x.test")
	_, err = db.Store.GetEmailUnsubscribe(ctx, orgID, "secret@x.test", 1)
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), "secret@x.test")
}
