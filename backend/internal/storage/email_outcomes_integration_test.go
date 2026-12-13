//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/email"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/migrations"
)

// sentEmail inserts an email delivery and records the provider's acceptance,
// as the outbox worker does once Resend returns a message id.
func sentEmail(t *testing.T, db *testutil.TestDB, orgID int, deliveryID, messageID string) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		id, err = db.Store.InsertNotificationDeliveryTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: deliveryID, Channel: notificationdelivery.ChannelEmail, State: notificationdelivery.StatePending,
		})
		return err
	}))
	require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, id, notificationdelivery.StateDelivered, nil, &messageID))
	return id
}

func callback(t *testing.T, db *testutil.TestDB, eventID, messageID string, kind email.EventType, at time.Time) {
	t.Helper()
	event := email.CallbackEvent{
		Provider: "resend", ProviderEventID: eventID, ProviderMessageID: messageID, Type: kind,
		OccurredAt: at, ReceivedAt: time.Now().UTC(),
	}
	if kind == email.EventBounced || kind == email.EventSuppressed {
		event.ReasonType = "Permanent"
	}
	require.NoError(t, db.Store.EmailCallbackConsumer().HandleEvent(context.Background(), event))
}

func outcomeOf(t *testing.T, db *testutil.TestDB, orgID int, deliveryID string) (notificationdelivery.State, *notificationdelivery.Outcome, *time.Time) {
	t.Helper()
	got, err := db.Store.GetNotificationDeliveryByDeliveryID(context.Background(), orgID, deliveryID)
	require.NoError(t, err)
	return got.State, got.Outcome, got.OutcomeAt
}

func TestEmailOutcome_CallbackAfterSend(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	at := time.Now().UTC().Truncate(time.Microsecond)
	sentEmail(t, db, orgID, "d1", "msg-1")
	sentEmail(t, db, orgID, "d-other", "msg-other")

	state, outcome, _ := outcomeOf(t, db, orgID, "d1")
	require.Equal(t, notificationdelivery.StateDelivered, state)
	require.Nil(t, outcome, "accepted with no callback yet: no outcome")

	callback(t, db, "evt-bounce", "msg-1", email.EventBounced, at)
	state, outcome, outcomeAt := outcomeOf(t, db, orgID, "d1")
	require.Equal(t, notificationdelivery.StateDelivered, state, "state keeps meaning accepted by the provider")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeBounced, *outcome)
	require.True(t, at.Equal(*outcomeAt))

	// A late or replayed delivered event, and a replayed bounce, change nothing.
	callback(t, db, "evt-delivered", "msg-1", email.EventDelivered, at.Add(time.Minute))
	callback(t, db, "evt-bounce", "msg-1", email.EventBounced, at.Add(time.Hour))
	_, outcome, outcomeAt = outcomeOf(t, db, orgID, "d1")
	require.Equal(t, notificationdelivery.OutcomeBounced, *outcome)
	require.True(t, at.Equal(*outcomeAt))

	// A complaint outranks a bounce whatever order they arrive in.
	callback(t, db, "evt-complaint", "msg-1", email.EventComplained, at.Add(-time.Minute))
	_, outcome, outcomeAt = outcomeOf(t, db, orgID, "d1")
	require.Equal(t, notificationdelivery.OutcomeComplained, *outcome)
	require.True(t, at.Add(-time.Minute).Equal(*outcomeAt))
	callback(t, db, "evt-bounce-2", "msg-1", email.EventBounced, at.Add(2*time.Hour))
	_, outcome, _ = outcomeOf(t, db, orgID, "d1")
	require.Equal(t, notificationdelivery.OutcomeComplained, *outcome)

	// The outcome links to the callback row that decided it.
	var provider, eventID string
	require.NoError(t, db.AdminPool.QueryRow(context.Background(),
		`SELECT outcome_provider, outcome_provider_event_id FROM trakrf.notification_deliveries WHERE delivery_id = 'd1'`).Scan(&provider, &eventID))
	require.Equal(t, "resend", provider)
	require.Equal(t, "evt-complaint", eventID)

	_, outcome, _ = outcomeOf(t, db, orgID, "d-other")
	require.Nil(t, outcome, "other messages are untouched")
}

func TestEmailOutcome_CallbackBeforeSendIsRecorded(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	at := time.Now().UTC().Truncate(time.Microsecond)
	// Resend can report a suppression before the worker has stored the id.
	callback(t, db, "evt-suppressed", "msg-early", email.EventSuppressed, at)
	sentEmail(t, db, orgID, "d-early", "msg-early")
	state, outcome, _ := outcomeOf(t, db, orgID, "d-early")
	require.Equal(t, notificationdelivery.StateDelivered, state)
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeSuppressed, *outcome)
}

func TestEmailOutcome_CallbackRetentionKeepsOutcome(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	sentEmail(t, db, orgID, "d1", "msg-1")
	callback(t, db, "evt-failed", "msg-1", email.EventFailed, time.Now().UTC())
	_, err := db.AdminPool.Exec(ctx, `DELETE FROM trakrf.email_callback_events`)
	require.NoError(t, err)
	_, outcome, outcomeAt := outcomeOf(t, db, orgID, "d1")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeFailed, *outcome)
	require.NotNil(t, outcomeAt)
}

func TestEmailOutcome_MigrationBackfillsAndRoundTrips(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	exec := func(name string) {
		t.Helper()
		sql, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		_, err = db.AdminPool.Exec(ctx, string(sql))
		require.NoError(t, err)
	}
	exec("000067_email_outcome_review_fixes.down.sql")
	exec("000066_email_outcome_soft_bounce.down.sql")
	exec("000065_email_delivery_outcome.down.sql")
	// Rows written before this migration: a sent email and its bounce.
	_, err := db.AdminPool.Exec(ctx, `INSERT INTO trakrf.notification_deliveries (org_id, delivery_id, channel, state, provider_message_id)
		VALUES ($1, 'old', 'email', 'delivered', 'msg-old'), ($1, 'fine', 'email', 'delivered', 'msg-fine')`, orgID)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.email_callback_events (provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at)
		VALUES ('resend', 'e1', 'msg-old', 'bounced', now(), now()), ('resend', 'e2', 'msg-fine', 'delivered', now(), now())`)
	require.NoError(t, err)
	exec("000065_email_delivery_outcome.up.sql")
	exec("000065_email_delivery_outcome.up.sql") // idempotent
	_, outcome, _ := outcomeOf(t, db, orgID, "old")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeBounced, *outcome)
	_, outcome, _ = outcomeOf(t, db, orgID, "fine")
	require.Nil(t, outcome)
}
