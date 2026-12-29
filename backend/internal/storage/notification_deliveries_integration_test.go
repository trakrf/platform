//go:build integration

package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/testutil"
)

func TestNotificationDelivery_InsertGetUpdate(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)

	var insertedID int64
	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		id, err := db.Store.InsertNotificationDeliveryTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "evt-1:contact-1:email",
			Channel:    notificationdelivery.ChannelEmail,
			State:      notificationdelivery.StatePending,
		})
		insertedID = id
		return err
	})
	require.NoError(t, err)
	require.NotZero(t, insertedID)

	got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "evt-1:contact-1:email")
	require.NoError(t, err)
	require.Equal(t, notificationdelivery.StatePending, got.State)
	require.Equal(t, 0, got.AttemptCount)

	providerMsgID := "resend-msg-123"
	err = db.Store.UpdateNotificationDeliveryState(ctx, orgID, insertedID, notificationdelivery.StateDelivered, nil, &providerMsgID)
	require.NoError(t, err)

	got, err = db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "evt-1:contact-1:email")
	require.NoError(t, err)
	require.Equal(t, notificationdelivery.StateDelivered, got.State)
	require.Equal(t, 1, got.AttemptCount)
	require.Equal(t, "resend-msg-123", *got.ProviderMessageID)
	require.NotNil(t, got.FinalizedAt)

	// Cross-org isolation: a different org must not see this row.
	// testutil.CreateTestAccount hardcodes identifier="test-org" (unique per
	// test DB), so a second org for cross-tenant checks goes through the
	// package's createOrg helper (see cross_org_helper_test.go) instead of a
	// second CreateTestAccount call, which would collide on that constraint.
	otherOrgID := createOrg(t, db.AdminPool, "Notification Delivery Org B", "notification-delivery-org-b")
	_, err = db.Store.GetNotificationDeliveryByDeliveryID(ctx, otherOrgID, "evt-1:contact-1:email")
	require.Error(t, err)
}

func TestNotificationDelivery_InsertIfAbsentRoundTripsRoutingContext(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-ND-ROUTE")
	r, err := db.Store.CreateNotificationRecipient(ctx, orgID, notificationrecipient.CreateRecipientRequest{
		Name: "Priya", Email: strPtr("priya@acme.test"),
	})
	require.NoError(t, err)

	eventID := testutil.CreateTestNotificationEvent(t, db, orgID, a.ID, "nd-route-1")
	payload := []byte(`{"to":"priya@acme.test","subject":"Asset moved","body":"hi"}`)
	d := notificationdelivery.NotificationDelivery{
		DeliveryID:  "evt-route-1:recipient:email",
		Channel:     notificationdelivery.ChannelEmail,
		State:       notificationdelivery.StatePending,
		EventID:     &eventID,
		RecipientID: &r.ID,
		AssetID:     &a.ID,
		Payload:     payload,
	}

	var firstID int64
	var inserted bool
	err = db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		firstID, inserted, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, d)
		return err
	})
	require.NoError(t, err)
	require.True(t, inserted)
	require.NotZero(t, firstID)

	got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, d.DeliveryID)
	require.NoError(t, err)
	require.Equal(t, firstID, got.ID)
	require.Equal(t, eventID, *got.EventID)
	require.Equal(t, r.ID, *got.RecipientID)
	require.Equal(t, a.ID, *got.AssetID)
	require.JSONEq(t, string(payload), string(got.Payload))

	// A second insert of the same delivery is a no-op, not a duplicate or an error.
	other := d
	otherEvent := testutil.CreateTestNotificationEvent(t, db, orgID, a.ID, "nd-route-2")
	other.EventID = &otherEvent
	other.Payload = []byte(`{"body":"changed"}`)
	var secondID int64
	err = db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		secondID, inserted, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, other)
		return err
	})
	require.NoError(t, err)
	require.False(t, inserted)
	require.Zero(t, secondID)

	got, err = db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, d.DeliveryID)
	require.NoError(t, err)
	require.Equal(t, firstID, got.ID)
	require.Equal(t, eventID, *got.EventID)
	require.JSONEq(t, string(payload), string(got.Payload))

	// The worker's lookup by River job ID reads the same columns.
	err = db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return db.Store.SetNotificationDeliveryRiverJobIDTx(ctx, tx, orgID, firstID, 424242)
	})
	require.NoError(t, err)
	byJob, err := db.Store.GetNotificationDeliveryByRiverJobID(ctx, orgID, 424242)
	require.NoError(t, err)
	require.Equal(t, eventID, *byJob.EventID)
	require.Equal(t, r.ID, *byJob.RecipientID)
	require.Equal(t, a.ID, *byJob.AssetID)
	require.JSONEq(t, string(payload), string(byJob.Payload))

	// The public id is the one an email may carry; it is never the internal id.
	var wantPublicID int64
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT public_id FROM trakrf.notification_deliveries WHERE id = $1`, firstID).Scan(&wantPublicID))
	require.NotZero(t, byJob.PublicID)
	require.Equal(t, wantPublicID, byJob.PublicID)
	require.NotEqual(t, byJob.ID, byJob.PublicID)
	require.Equal(t, wantPublicID, got.PublicID)
}

func TestNotificationDelivery_InsertIfAbsentNilRoutingContextReadsBackNil(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)

	var inserted bool
	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		_, inserted, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "evt-bare:recipient:sms",
			Channel:    notificationdelivery.ChannelSMS,
			State:      notificationdelivery.StatePending,
			Payload:    []byte{},
		})
		return err
	})
	require.NoError(t, err)
	require.True(t, inserted)

	got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "evt-bare:recipient:sms")
	require.NoError(t, err)
	require.Nil(t, got.EventID)
	require.Nil(t, got.RecipientID)
	require.Nil(t, got.AssetID)
	require.Nil(t, got.Payload)
}

func TestNotificationDelivery_EventMustBelongToTheOrgAndOutliveItsDeliveries(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	otherOrgID := createOrg(t, db.AdminPool, "Notification Event Org B", "notification-event-org-b")
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-ND-EVENT")
	otherAsset := testutil.CreateTestAsset(t, db.AdminPool, otherOrgID, "ASSET-ND-EVENT-OTHER")
	eventID := testutil.CreateTestNotificationEvent(t, db, orgID, a.ID, "nd-event-fk")
	otherEventID := testutil.CreateTestNotificationEvent(t, db, otherOrgID, otherAsset.ID, "nd-event-fk-other")

	insert := func(deliveryID string, event int) error {
		return db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
			_, _, err := db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
				DeliveryID: deliveryID,
				Channel:    notificationdelivery.ChannelEmail,
				State:      notificationdelivery.StatePending,
				EventID:    &event,
			})
			return err
		})
	}

	require.Error(t, insert("evt-fk:other-org:email", otherEventID), "an event from another org is rejected")
	require.NoError(t, insert("evt-fk:own-org:email", eventID))

	_, err := db.AdminPool.Exec(ctx, `DELETE FROM trakrf.notification_events WHERE id = $1`, eventID)
	require.Error(t, err, "an event with deliveries cannot be deleted")
}

// createDeliveryMember inserts a user who belongs to orgID and returns its id.
func createDeliveryMember(t *testing.T, db *testutil.TestDB, orgID int, email string) int {
	t.Helper()
	ctx := context.Background()
	var userID int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.users (email, name, password_hash) VALUES ($1, $1, 'hash') RETURNING id`,
		email).Scan(&userID))
	_, err := db.AdminPool.Exec(ctx,
		`INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'operator')`, orgID, userID)
	require.NoError(t, err)
	return userID
}

func TestNotificationDelivery_InAppRoundTripsMember(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	a := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-ND-INAPP")
	userID := createDeliveryMember(t, db, orgID, "inapp-member@acme.test")
	eventID := testutil.CreateTestNotificationEvent(t, db, orgID, a.ID, "nd-inapp-1")
	payload := []byte(`{"subject":"Asset moved","body":"hi"}`)

	var inserted bool
	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		_, inserted, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "evt-inapp-1:member:in_app",
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			EventID:    &eventID,
			AssetID:    &a.ID,
			UserID:     &userID,
			Payload:    payload,
		})
		return err
	})
	require.NoError(t, err)
	require.True(t, inserted)

	got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "evt-inapp-1:member:in_app")
	require.NoError(t, err)
	require.Equal(t, notificationdelivery.ChannelInApp, got.Channel)
	require.NotNil(t, got.UserID)
	require.Equal(t, userID, *got.UserID)
	require.Nil(t, got.RecipientID)
	require.Nil(t, got.ViewedAt)
	require.Equal(t, eventID, *got.EventID)
	require.Equal(t, a.ID, *got.AssetID)
	require.JSONEq(t, string(payload), string(got.Payload))
}

// requireCheckViolation asserts err is the named CHECK constraint refusing a row.
func requireCheckViolation(t *testing.T, err error, constraint string) {
	t.Helper()
	require.Error(t, err)
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "want a Postgres error, got %v", err)
	require.Equal(t, sqlStateCheck, pgErr.Code)
	require.Equal(t, constraint, pgErr.ConstraintName)
}

func TestNotificationDelivery_TargetRulesAreEnforced(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	userID := createDeliveryMember(t, db, orgID, "target-member@acme.test")
	r, err := db.Store.CreateNotificationRecipient(ctx, orgID, notificationrecipient.CreateRecipientRequest{
		Name: "Target Contact", Email: strPtr("target-contact@acme.test"),
	})
	require.NoError(t, err)

	insert := func(d notificationdelivery.NotificationDelivery) error {
		return db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
			_, _, err := db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, d)
			return err
		})
	}

	cases := []struct {
		name     string
		delivery notificationdelivery.NotificationDelivery
	}{
		{"in-app row without a member", notificationdelivery.NotificationDelivery{
			DeliveryID: "rule:in_app:no-member", Channel: notificationdelivery.ChannelInApp,
			State: notificationdelivery.StatePending,
		}},
		{"in-app row with a member and a contact", notificationdelivery.NotificationDelivery{
			DeliveryID: "rule:in_app:member-and-contact", Channel: notificationdelivery.ChannelInApp,
			State: notificationdelivery.StatePending, UserID: &userID, RecipientID: &r.ID,
		}},
		{"email row with a member", notificationdelivery.NotificationDelivery{
			DeliveryID: "rule:email:member", Channel: notificationdelivery.ChannelEmail,
			State: notificationdelivery.StatePending, UserID: &userID, RecipientID: &r.ID,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireCheckViolation(t, insert(tc.delivery), "notification_deliveries_target_check")
		})
	}

	t.Run("viewed time on an email row", func(t *testing.T) {
		var id int64
		require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
			var err error
			id, _, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
				DeliveryID: "rule:email:viewed", Channel: notificationdelivery.ChannelEmail,
				State: notificationdelivery.StatePending, RecipientID: &r.ID,
			})
			return err
		}))
		_, err := db.AdminPool.Exec(ctx,
			`UPDATE trakrf.notification_deliveries SET viewed_at = now() WHERE id = $1`, id)
		requireCheckViolation(t, err, "notification_deliveries_viewed_check")
	})
}

func TestNotificationDelivery_LegacyRowsStillValid(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)

	// Rows written before routing was recorded have neither a contact nor a member.
	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := db.Store.InsertNotificationDeliveryTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "evt-legacy:contact:email",
			Channel:    notificationdelivery.ChannelEmail,
			State:      notificationdelivery.StatePending,
		})
		return err
	})
	require.NoError(t, err)

	got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "evt-legacy:contact:email")
	require.NoError(t, err)
	require.Nil(t, got.RecipientID)
	require.Nil(t, got.UserID)
	require.Nil(t, got.ViewedAt)
}

// insertInApp writes a pending in-app delivery for userID in orgID.
func insertInApp(t *testing.T, db *testutil.TestDB, orgID, userID int, deliveryID string) error {
	t.Helper()
	ctx := context.Background()
	return db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, _, err := db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: deliveryID,
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			UserID:     &userID,
		})
		return err
	})
}

// requireForeignKeyViolation asserts err is Postgres refusing a missing
// reference. The membership trigger raises the same code as a foreign key.
func requireForeignKeyViolation(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "want a Postgres error, got %v", err)
	require.Equal(t, sqlStateForeignKey, pgErr.Code, pgErr.Message)
}

func TestNotificationDelivery_InAppMemberMustBelongToTheOrg(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	otherOrgID := createOrg(t, db.AdminPool, "In-App Member Org B", "in-app-member-org-b")
	member := createDeliveryMember(t, db, orgID, "member@acme.test")
	outsider := createDeliveryMember(t, db, otherOrgID, "outsider@acme.test")
	former := createDeliveryMember(t, db, orgID, "former@acme.test")
	_, err := db.AdminPool.Exec(ctx,
		`UPDATE trakrf.org_users SET deleted_at = now() WHERE org_id = $1 AND user_id = $2`, orgID, former)
	require.NoError(t, err)

	require.NoError(t, insertInApp(t, db, orgID, member, "member:member:in_app"))
	requireForeignKeyViolation(t, insertInApp(t, db, orgID, outsider, "member:outsider:in_app"))
	requireForeignKeyViolation(t, insertInApp(t, db, orgID, former, "member:former:in_app"))
}

func TestNotificationDelivery_InAppCannotMoveToANonMember(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	otherOrgID := createOrg(t, db.AdminPool, "In-App Move Org B", "in-app-move-org-b")
	member := createDeliveryMember(t, db, orgID, "move-member@acme.test")
	outsider := createDeliveryMember(t, db, otherOrgID, "move-outsider@acme.test")
	require.NoError(t, insertInApp(t, db, orgID, member, "move:member:in_app"))

	_, err := db.AdminPool.Exec(ctx,
		`UPDATE trakrf.notification_deliveries SET user_id = $1 WHERE delivery_id = 'move:member:in_app'`, outsider)
	requireForeignKeyViolation(t, err)
}

func TestNotificationDelivery_InAppRowsSurviveMemberRemoval(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	leaver := createDeliveryMember(t, db, orgID, "leaver@acme.test")
	stayer := createDeliveryMember(t, db, orgID, "stayer@acme.test")

	require.NoError(t, insertInApp(t, db, orgID, leaver, "removal:leaver:in_app"))
	require.NoError(t, insertInApp(t, db, orgID, stayer, "removal:stayer:in_app"))
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := db.Store.InsertNotificationDeliveryTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "removal:contact:email",
			Channel:    notificationdelivery.ChannelEmail,
			State:      notificationdelivery.StatePending,
		})
		return err
	}))

	require.NoError(t, db.Store.RemoveMember(ctx, orgID, leaver))

	got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "removal:leaver:in_app")
	require.NoError(t, err, "the removed member's in-app row is kept for the audit trail")
	require.NotNil(t, got.UserID)
	require.Equal(t, leaver, *got.UserID)
	for _, id := range []string{"removal:stayer:in_app", "removal:contact:email"} {
		_, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, id)
		require.NoError(t, err, id)
	}

	// The membership is checked only when org_id or user_id change, so the
	// kept row can still finish.
	require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, got.ID,
		notificationdelivery.StateDelivered, nil, nil))
}

// Re-enqueueing an event after a member left is a duplicate for their in-app
// row, not an error that rolls back the event's other deliveries.
func TestNotificationDelivery_ReenqueueAfterMemberRemovalIsADuplicate(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	leaver := createDeliveryMember(t, db, orgID, "reenqueue-leaver@acme.test")
	require.NoError(t, insertInApp(t, db, orgID, leaver, "reenqueue:leaver:in_app"))
	require.NoError(t, db.Store.RemoveMember(ctx, orgID, leaver))

	var inAppInserted, emailInserted bool
	var inAppID int64
	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		inAppID, inAppInserted, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "reenqueue:leaver:in_app",
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			UserID:     &leaver,
		})
		if err != nil {
			return err
		}
		_, emailInserted, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "reenqueue:contact:email",
			Channel:    notificationdelivery.ChannelEmail,
			State:      notificationdelivery.StatePending,
		})
		return err
	})
	require.NoError(t, err)
	require.False(t, inAppInserted, "the existing in-app row is a duplicate")
	require.Zero(t, inAppID)
	require.True(t, emailInserted)

	_, err = db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, "reenqueue:contact:email")
	require.NoError(t, err, "the email row in the same transaction committed")

	// A new in-app row for the removed member is still refused.
	requireForeignKeyViolation(t, insertInApp(t, db, orgID, leaver, "reenqueue:leaver:in_app:new"))
}

func TestNotificationDelivery_PlainInsertRefusesInApp(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	userID := createDeliveryMember(t, db, orgID, "plain-insert@acme.test")

	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := db.Store.InsertNotificationDeliveryTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: "plain:member:in_app",
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			UserID:     &userID,
		})
		return err
	})
	require.ErrorContains(t, err, "in-app deliveries need routing context: use InsertNotificationDeliveryIfAbsentTx")
	var pgErr *pgconn.PgError
	require.False(t, errors.As(err, &pgErr), "refused before reaching the database")
}
