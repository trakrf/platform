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

func bounce(t *testing.T, db *testutil.TestDB, eventID, messageID, reasonType string, at time.Time) {
	t.Helper()
	require.NoError(t, db.Store.EmailCallbackConsumer().HandleEvent(context.Background(), email.CallbackEvent{
		Provider: "resend", ProviderEventID: eventID, ProviderMessageID: messageID, Type: email.EventBounced,
		OccurredAt: at, ReceivedAt: time.Now().UTC(), ReasonType: reasonType,
	}))
}

// A soft bounce means the receiving server rejected this email (mailbox full,
// too large), so the alert did not arrive. Some come from autoresponders: a
// delivered event for the same message, in either order, cancels a soft bounce
// and only a soft bounce.
func TestEmailOutcome_SoftBounce(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	at := time.Now().UTC().Truncate(time.Microsecond)
	want := func(deliveryID string, expected notificationdelivery.Outcome) {
		t.Helper()
		_, outcome, _ := outcomeOf(t, db, orgID, deliveryID)
		if expected == "" {
			require.Nil(t, outcome, deliveryID)
			return
		}
		require.NotNil(t, outcome, deliveryID)
		require.Equal(t, expected, *outcome, deliveryID)
	}

	// Resend's docs use both names.
	for _, label := range []string{"Transient", "Temporary"} {
		id := "d-" + label
		sentEmail(t, db, orgID, id, "msg-"+label)
		bounce(t, db, "evt-"+label, "msg-"+label, label, at)
		want(id, notificationdelivery.OutcomeBounced)
		callback(t, db, "evt-ok-"+label, "msg-"+label, email.EventDelivered, at.Add(time.Second))
		want(id, "")
	}

	sentEmail(t, db, orgID, "d-delivered-first", "msg-delivered-first")
	callback(t, db, "evt-first-ok", "msg-delivered-first", email.EventDelivered, at)
	bounce(t, db, "evt-first-soft", "msg-delivered-first", "Transient", at.Add(time.Second))
	want("d-delivered-first", "")
	bounce(t, db, "evt-first-hard", "msg-delivered-first", "Permanent", at.Add(time.Minute))
	want("d-delivered-first", notificationdelivery.OutcomeBounced)

	// The next event in rank decides once the soft bounce is cancelled.
	sentEmail(t, db, orgID, "d-mixed", "msg-mixed")
	bounce(t, db, "evt-mixed-soft", "msg-mixed", "Transient", at)
	callback(t, db, "evt-mixed-failed", "msg-mixed", email.EventFailed, at)
	callback(t, db, "evt-mixed-ok", "msg-mixed", email.EventDelivered, at)
	want("d-mixed", notificationdelivery.OutcomeFailed)

	// An unlabelled bounce is not known to be soft, so delivered does not cancel it.
	sentEmail(t, db, orgID, "d-untyped", "msg-untyped")
	bounce(t, db, "evt-untyped", "msg-untyped", "", at)
	callback(t, db, "evt-untyped-ok", "msg-untyped", email.EventDelivered, at)
	want("d-untyped", notificationdelivery.OutcomeBounced)
}

// During a rollout the old version still stores callbacks without computing
// the outcome. The database does it, so none of them is missed.
func TestEmailOutcome_CallbackStoredByAnOlderVersion(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	sentEmail(t, db, orgID, "d-old", "msg-old")
	_, err := db.AppPool.Exec(context.Background(), `INSERT INTO trakrf.email_callback_events
		(provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at)
		VALUES ('resend', 'evt-old', 'msg-old', 'suppressed', now(), now())`)
	require.NoError(t, err)
	_, outcome, _ := outcomeOf(t, db, orgID, "d-old")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeSuppressed, *outcome)
}

// The function runs as its owner, so a caller's temp tables must not stand in
// for the real ones: their triggers would run with the owner's rights.
func TestEmailOutcome_IgnoresCallersTempTables(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	sentEmail(t, db, orgID, "d-real", "msg-real")
	require.NoError(t, pgx.BeginFunc(ctx, db.AppPool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			CREATE TEMP TABLE email_callback_events (LIKE trakrf.email_callback_events) ON COMMIT DROP;
			CREATE TEMP TABLE notification_deliveries (LIKE trakrf.notification_deliveries) ON COMMIT DROP;
			GRANT ALL ON pg_temp.email_callback_events, pg_temp.notification_deliveries TO PUBLIC;
			INSERT INTO pg_temp.email_callback_events (provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at, created_at)
			VALUES ('resend', 'evt-fake', 'msg-real', 'complained', now(), now(), now());
			INSERT INTO pg_temp.notification_deliveries (id, org_id, delivery_id, channel, state, provider_message_id, public_id, attempt_count, created_at)
			VALUES (1, 1, 'fake', 'email', 'delivered', 'msg-real', 1, 0, now())`)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `SELECT trakrf.apply_email_delivery_outcome('msg-real')`); err != nil {
			return err
		}
		var touched int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM pg_temp.notification_deliveries WHERE outcome IS NOT NULL`).Scan(&touched); err != nil {
			return err
		}
		require.Zero(t, touched, "the function used the caller's temp tables")
		return nil
	}))
}

// Recording a send must survive a failure to work out its outcome: otherwise
// the job retries and an SMS, which has no idempotency key, is sent twice.
func TestEmailOutcome_FailureKeepsTheSend(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	_, err := db.AdminPool.Exec(ctx, `CREATE OR REPLACE FUNCTION trakrf.apply_email_delivery_outcome(p_message_id text)
		RETURNS TABLE (delivery_org_id bigint, delivery_row_id bigint) LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$`)
	require.NoError(t, err)

	for _, channel := range []notificationdelivery.Channel{notificationdelivery.ChannelEmail, notificationdelivery.ChannelSMS} {
		deliveryID, messageID := "d-"+string(channel), "msg-"+string(channel)
		var id int64
		require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
			var err error
			id, err = db.Store.InsertNotificationDeliveryTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
				DeliveryID: deliveryID, Channel: channel, State: notificationdelivery.StatePending,
			})
			return err
		}))
		require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, id, notificationdelivery.StateDelivered, nil, &messageID))
		got, err := db.Store.GetNotificationDeliveryByDeliveryID(ctx, orgID, deliveryID)
		require.NoError(t, err)
		require.Equal(t, notificationdelivery.StateDelivered, got.State)
		require.Equal(t, messageID, *got.ProviderMessageID)
	}
}

// The function bypasses row security, so only roles granted it explicitly
// (the app role) may call it, not every role on the database.
func TestEmailOutcome_FunctionIsNotGrantedToPublic(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	var publicCanRun bool
	require.NoError(t, db.AdminPool.QueryRow(context.Background(), `
		SELECT bool_or(p.proacl IS NULL
		    OR EXISTS (SELECT 1 FROM aclexplode(p.proacl) a WHERE a.grantee = 0 AND a.privilege_type = 'EXECUTE'))
		  FROM pg_proc p
		 WHERE p.oid IN ('trakrf.apply_email_delivery_outcome(text)'::regprocedure, 'trakrf.apply_email_callback_outcome()'::regprocedure)`).Scan(&publicCanRun))
	require.False(t, publicCanRun)
}

// 000066 ignored soft bounces; 000067 counts them again and recomputes the
// messages that are already stored.
func TestEmailOutcome_MigrationRecountsSoftBounces(t *testing.T) {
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
	_, err := db.AdminPool.Exec(ctx, `INSERT INTO trakrf.notification_deliveries (org_id, delivery_id, channel, state, provider_message_id)
		VALUES ($1, 'soft', 'email', 'delivered', 'msg-soft'), ($1, 'auto', 'email', 'delivered', 'msg-auto'),
		       ($1, 'late', 'email', 'delivered', 'msg-late')`, orgID)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.email_callback_events
		(provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at, reason_type)
		VALUES ('resend', 'e-soft', 'msg-soft', 'bounced', now(), now(), 'Transient'),
		       ('resend', 'e-auto', 'msg-auto', 'bounced', now(), now(), 'Transient'),
		       ('resend', 'e-auto-ok', 'msg-auto', 'delivered', now(), now(), NULL),
		       ('resend', 'e-late', 'msg-late', 'bounced', now(), now(), 'Permanent')`)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `SELECT trakrf.apply_email_delivery_outcome('msg-soft')`)
	require.NoError(t, err)
	_, outcome, _ := outcomeOf(t, db, orgID, "soft")
	require.Nil(t, outcome, "000066 ignores a soft bounce")

	exec("000067_email_outcome_review_fixes.up.sql")
	exec("000067_email_outcome_review_fixes.up.sql") // idempotent
	for id, bounced := range map[string]bool{"soft": true, "auto": false, "late": true} {
		_, outcome, _ = outcomeOf(t, db, orgID, id)
		require.Equal(t, bounced, outcome != nil, id)
	}

	exec("000067_email_outcome_review_fixes.down.sql")
	_, outcome, _ = outcomeOf(t, db, orgID, "soft")
	require.Nil(t, outcome, "the older function never records a soft bounce")
	_, outcome, _ = outcomeOf(t, db, orgID, "late")
	require.NotNil(t, outcome)
}
