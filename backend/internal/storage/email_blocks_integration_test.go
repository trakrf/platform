//go:build integration

package storage_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/email"
	"github.com/trakrf/platform/backend/internal/testutil"
)

// queueEmail inserts an email delivery whose rendered message goes to address.
func queueEmail(t *testing.T, db *testutil.TestDB, orgID int, deliveryID, address string) int64 {
	t.Helper()
	ctx := context.Background()
	payload, err := json.Marshal(map[string]any{"to": address, "subject": "Asset moved"})
	require.NoError(t, err)
	var id int64
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		id, _, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: deliveryID, Channel: notificationdelivery.ChannelEmail, State: notificationdelivery.StatePending, Payload: payload,
		})
		return err
	}))
	return id
}

func accept(t *testing.T, db *testutil.TestDB, orgID int, id int64, messageID string) {
	t.Helper()
	require.NoError(t, db.Store.UpdateNotificationDeliveryState(context.Background(), orgID, id, notificationdelivery.StateDelivered, nil, &messageID))
}

func report(t *testing.T, db *testutil.TestDB, eventID, messageID string, kind email.EventType, reasonType, reasonSubtype string) {
	t.Helper()
	require.NoError(t, db.Store.EmailCallbackConsumer().HandleEvent(context.Background(), email.CallbackEvent{
		Provider: "resend", ProviderEventID: eventID, ProviderMessageID: messageID, Type: kind,
		OccurredAt: time.Now().UTC(), ReceivedAt: time.Now().UTC(), ReasonType: reasonType, ReasonSubtype: reasonSubtype,
	}))
}

func blocked(t *testing.T, db *testutil.TestDB, orgID int, address string) bool {
	t.Helper()
	got, err := db.Store.IsSuppressed(context.Background(), orgID, notificationdelivery.ChannelEmail, address, 0)
	require.NoError(t, err)
	return got
}

type suppressionRow struct {
	Reason, Provider, EventID string
}

func suppressionsFor(t *testing.T, db *testutil.TestDB, orgID int, address string) []suppressionRow {
	t.Helper()
	rows, err := db.AdminPool.Query(context.Background(), `SELECT reason, COALESCE(email_provider, ''), COALESCE(email_provider_event_id, '')
		FROM trakrf.notification_suppressions WHERE org_id = $1 AND lower(address) = lower($2) ORDER BY id`, orgID, address)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[suppressionRow])
	require.NoError(t, err)
	return got
}

func TestEmailBlock_WhatStopsSending(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	for _, tc := range []struct {
		name                  string
		kind                  email.EventType
		reasonType, reasonSub string
		reason                string // empty: not blocked
	}{
		{"hard bounce", email.EventBounced, "Permanent", "General", "email_bounce"},
		{"hard bounce, lower case", email.EventBounced, "permanent", "", "email_bounce"},
		{"bounce to a suppressed address", email.EventBounced, "", "Suppressed", "email_bounce"},
		{"spam complaint", email.EventComplained, "", "", "email_complaint"},
		{"refused by provider suppression list", email.EventSuppressed, "OnAccountSuppressionList", "", "email_bounce"},
		{"temporary bounce", email.EventBounced, "Temporary", "MailboxFull", ""},
		{"transient bounce", email.EventBounced, "Transient", "General", ""},
		{"undetermined bounce", email.EventBounced, "Undetermined", "", ""},
		{"bounce without detail", email.EventBounced, "", "", ""},
		{"failed send", email.EventFailed, "", "", ""},
		{"delivered", email.EventDelivered, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address := "person+" + tc.name + "@example.com"
			id := queueEmail(t, db, orgID, "d-"+tc.name, address)
			accept(t, db, orgID, id, "m-"+tc.name)
			report(t, db, "e-"+tc.name, "m-"+tc.name, tc.kind, tc.reasonType, tc.reasonSub)
			require.Equal(t, tc.reason != "", blocked(t, db, orgID, address))
			rows := suppressionsFor(t, db, orgID, address)
			if tc.reason == "" {
				require.Empty(t, rows)
				return
			}
			require.Equal(t, []suppressionRow{{tc.reason, "resend", "e-" + tc.name}}, rows, "linked to the callback that caused it")
		})
	}
}

func TestEmailBlock_PerOrgPerAddressAndIdempotent(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgA := testutil.CreateTestAccount(t, db.AdminPool)
	orgB := createOrg(t, db.AdminPool, "Email Block Org B", "email-block-org-b")
	const address = "shared@example.com"
	idA := queueEmail(t, db, orgA, "d-a", address)
	idB := queueEmail(t, db, orgB, "d-b", address)
	accept(t, db, orgA, idA, "m-a")
	accept(t, db, orgB, idB, "m-b")

	report(t, db, "e-a", "m-a", email.EventBounced, "Permanent", "General")
	report(t, db, "e-a", "m-a", email.EventBounced, "Permanent", "General")  // replay
	report(t, db, "e-a2", "m-a", email.EventComplained, "", "")              // later complaint
	report(t, db, "e-a3", "m-a", email.EventBounced, "Permanent", "General") // second bounce event
	require.True(t, blocked(t, db, orgA, address))
	require.True(t, blocked(t, db, orgA, "SHARED@example.com"), "case does not matter")
	require.False(t, blocked(t, db, orgB, address), "another org's bounce does not block this one")
	require.False(t, blocked(t, db, orgA, "corrected@example.com"), "a corrected address is not blocked")
	rows := suppressionsFor(t, db, orgA, address)
	require.Equal(t, []suppressionRow{{"email_bounce", "resend", "e-a"}, {"email_complaint", "resend", "e-a2"}}, rows)

	// An operator-cleared block is not re-created when the same event is replayed.
	_, err := db.AdminPool.Exec(ctx, `UPDATE trakrf.notification_suppressions SET cleared_at = now() WHERE org_id = $1`, orgA)
	require.NoError(t, err)
	report(t, db, "e-a", "m-a", email.EventBounced, "Permanent", "General")
	require.False(t, blocked(t, db, orgA, address))
}

func TestEmailBlock_CallbackBeforeMessageIDStored(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	const address = "early@example.com"
	id := queueEmail(t, db, orgID, "d-early", address)
	report(t, db, "e-early", "m-early", email.EventSuppressed, "OnAccountSuppressionList", "")
	require.False(t, blocked(t, db, orgID, address))
	accept(t, db, orgID, id, "m-early")
	require.True(t, blocked(t, db, orgID, address))
}

func TestEmailBlock_SingleAssetUnsubscribeDoesNotHideBounce(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	const address = "unsub@example.com"
	var assetID int
	require.NoError(t, db.AdminPool.QueryRow(ctx, `INSERT INTO trakrf.assets (org_id, external_key, name) VALUES ($1, 'A-1', 'Forklift') RETURNING id`, orgID).Scan(&assetID))
	require.NoError(t, db.Store.SetEmailUnsubscribed(ctx, orgID, address, &assetID, true))
	require.False(t, blocked(t, db, orgID, address))
	id := queueEmail(t, db, orgID, "d-unsub", address)
	accept(t, db, orgID, id, "m-unsub")
	report(t, db, "e-unsub", "m-unsub", email.EventBounced, "Permanent", "General")
	require.True(t, blocked(t, db, orgID, address))
}

// A failing block must not undo what is already recorded: the send (or the job
// sends it again) and the callback (or it is refused for good).
func TestEmailBlock_FailureKeepsTheSendAndTheCallback(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	exec := func(sql string) {
		t.Helper()
		_, err := db.AdminPool.Exec(ctx, sql)
		require.NoError(t, err)
	}
	exec(`CREATE FUNCTION trakrf.test_refuse_block() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$`)
	exec(`CREATE TRIGGER test_refuse_block BEFORE INSERT ON trakrf.notification_suppressions FOR EACH ROW EXECUTE FUNCTION trakrf.test_refuse_block()`)
	requireBounced := func(deliveryID, messageID string) {
		t.Helper()
		got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, deliveryID)
		require.NoError(t, err)
		require.Equal(t, notificationdelivery.StateDelivered, got.State)
		require.Equal(t, messageID, *got.ProviderMessageID)
		require.NotNil(t, got.Outcome)
		require.Equal(t, notificationdelivery.OutcomeBounced, *got.Outcome)
	}
	bounced := func(messageID string) email.CallbackEvent {
		return email.CallbackEvent{
			Provider: "resend", ProviderEventID: "e-" + messageID, ProviderMessageID: messageID, Type: email.EventBounced,
			OccurredAt: time.Now().UTC(), ReceivedAt: time.Now().UTC(), ReasonType: "Permanent",
		}
	}

	// The callback came first, so storing the message id is what blocks.
	early := queueEmail(t, db, orgID, "d-early", "early@example.com")
	require.NoError(t, db.Store.EmailCallbackConsumer().HandleEvent(ctx, bounced("m-early")))
	accept(t, db, orgID, early, "m-early") // requires no error
	requireBounced("d-early", "m-early")

	// The callback came after: it is kept, and the error asks for a retry.
	late := queueEmail(t, db, orgID, "d-late", "late@example.com")
	accept(t, db, orgID, late, "m-late")
	require.Error(t, db.Store.EmailCallbackConsumer().HandleEvent(ctx, bounced("m-late")))
	requireBounced("d-late", "m-late")
	require.False(t, blocked(t, db, orgID, "late@example.com"))

	exec(`DROP TRIGGER test_refuse_block ON trakrf.notification_suppressions`)
	require.NoError(t, db.Store.EmailCallbackConsumer().HandleEvent(ctx, bounced("m-late")))
	require.True(t, blocked(t, db, orgID, "late@example.com"), "the retried callback blocks the address")
}
