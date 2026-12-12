//go:build integration

package storage_test

import (
	"context"
	"testing"
	"time"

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

// A soft bounce (mailbox full, server busy) is retried by the receiving side
// and usually arrives later, so it must not mark the alert as not delivered.
func TestEmailOutcome_SoftBounceIsNotAnOutcome(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	at := time.Now().UTC().Truncate(time.Microsecond)
	sentEmail(t, db, orgID, "d-soft", "msg-soft")

	bounce(t, db, "evt-soft", "msg-soft", "Transient", at)
	bounce(t, db, "evt-soft-lower", "msg-soft", "transient", at.Add(time.Second))
	_, outcome, _ := outcomeOf(t, db, orgID, "d-soft")
	require.Nil(t, outcome, "a soft bounce is not a failed delivery")

	// A hard bounce after it still counts.
	bounce(t, db, "evt-hard", "msg-soft", "Permanent", at.Add(time.Minute))
	_, outcome, _ = outcomeOf(t, db, orgID, "d-soft")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeBounced, *outcome)

	// A bounce with no type (stored before types were kept) still counts.
	sentEmail(t, db, orgID, "d-untyped", "msg-untyped")
	bounce(t, db, "evt-untyped", "msg-untyped", "", at)
	_, outcome, _ = outcomeOf(t, db, orgID, "d-untyped")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeBounced, *outcome)
}

// The function bypasses row security, so only roles granted it explicitly
// (the app role) may call it, not every role on the database.
func TestEmailOutcome_FunctionIsNotGrantedToPublic(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	var publicCanRun bool
	require.NoError(t, db.AdminPool.QueryRow(context.Background(), `
		SELECT p.proacl IS NULL
		    OR EXISTS (SELECT 1 FROM aclexplode(p.proacl) a WHERE a.grantee = 0 AND a.privilege_type = 'EXECUTE')
		  FROM pg_proc p
		 WHERE p.oid = 'trakrf.apply_email_delivery_outcome(text)'::regprocedure`).Scan(&publicCanRun))
	require.False(t, publicCanRun)
}

// Outcomes the earlier version recorded from soft bounces are cleared.
func TestEmailOutcome_MigrationClearsSoftBounceOutcomes(t *testing.T) {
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
	exec("000066_email_outcome_soft_bounce.down.sql")
	_, err := db.AdminPool.Exec(ctx, `INSERT INTO trakrf.notification_deliveries (org_id, delivery_id, channel, state, provider_message_id)
		VALUES ($1, 'soft', 'email', 'delivered', 'msg-soft'), ($1, 'mixed', 'email', 'delivered', 'msg-mixed'),
		       ($1, 'hard', 'email', 'delivered', 'msg-hard')`, orgID)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.email_callback_events
		(provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at, reason_type)
		VALUES ('resend', 'e-soft', 'msg-soft', 'bounced', now(), now(), 'Transient'),
		       ('resend', 'e-mixed-soft', 'msg-mixed', 'bounced', now() - interval '1 hour', now(), 'Transient'),
		       ('resend', 'e-mixed-fail', 'msg-mixed', 'failed', now(), now(), NULL),
		       ('resend', 'e-hard', 'msg-hard', 'bounced', now(), now(), 'Permanent')`)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `SELECT trakrf.apply_email_delivery_outcome(m) FROM unnest(ARRAY['msg-soft','msg-mixed','msg-hard']) m`)
	require.NoError(t, err)
	_, outcome, _ := outcomeOf(t, db, orgID, "soft")
	require.NotNil(t, outcome, "the earlier version counts a soft bounce")

	exec("000066_email_outcome_soft_bounce.up.sql")
	exec("000066_email_outcome_soft_bounce.up.sql") // idempotent
	_, outcome, _ = outcomeOf(t, db, orgID, "soft")
	require.Nil(t, outcome)
	_, outcome, _ = outcomeOf(t, db, orgID, "mixed")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeFailed, *outcome, "the next event in rank decides")
	_, outcome, _ = outcomeOf(t, db, orgID, "hard")
	require.NotNil(t, outcome)
	require.Equal(t, notificationdelivery.OutcomeBounced, *outcome)
}
