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

func TestGetAlertEmail(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newAlertFixture(t, db)
	var otherOrg int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.organizations (name, identifier, is_active) VALUES ('Other Co', 'other-co', true) RETURNING id`,
	).Scan(&otherOrg))
	var address, assetName, orgName string
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		SELECT d.payload->>'to', a.name, o.name
		FROM trakrf.notification_deliveries d
		JOIN trakrf.assets a ON a.id = d.asset_id
		JOIN trakrf.organizations o ON o.id = d.org_id
		WHERE d.public_id = $1`, f.alarmEmail).Scan(&address, &assetName, &orgName))
	require.NotEmpty(t, address)

	got, err := db.Store.GetAlertEmail(ctx, f.orgID, f.alarmEmail)
	require.NoError(t, err)
	require.Equal(t, &storage.AlertEmail{
		Address: address, AssetID: f.assetA, AssetName: assetName, OrgName: orgName,
	}, got)

	t.Run("still works after the contact's address is changed", func(t *testing.T) {
		_, err := db.AdminPool.Exec(ctx,
			`UPDATE trakrf.notification_recipients SET email = 'new@x.test' WHERE id = $1`, f.alice)
		require.NoError(t, err)
		got, err := db.Store.GetAlertEmail(ctx, f.orgID, f.alarmEmail)
		require.NoError(t, err)
		require.Equal(t, address, got.Address, "the link belongs to the address the email went to")
	})

	var internalID int64
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT id FROM trakrf.notification_deliveries WHERE public_id = $1`, f.alarmEmail).Scan(&internalID))
	for name, c := range map[string]struct {
		org int
		id  int64
	}{
		"another org":     {otherOrg, f.alarmEmail},
		"a text message":  {f.orgID, f.alarmSMS},
		"the internal id": {f.orgID, internalID},
	} {
		t.Run("finds nothing for "+name, func(t *testing.T) {
			got, err := db.Store.GetAlertEmail(ctx, c.org, c.id)
			require.NoError(t, err)
			require.Nil(t, got)
		})
	}
}
