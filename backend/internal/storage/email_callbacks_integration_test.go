//go:build integration

package storage_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/notification/email"
	"github.com/trakrf/platform/backend/internal/testutil"
	"github.com/trakrf/platform/backend/migrations"
)

func TestEmailCallbackPersistence(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	consumer := db.Store.EmailCallbackConsumer()
	at := time.Now().UTC().Truncate(time.Microsecond)
	event := email.CallbackEvent{Provider: "resend", ProviderEventID: "event-1", ProviderMessageID: "uncorrelated-message", Type: email.EventDelivered, OccurredAt: at.Add(-time.Hour), ReceivedAt: at}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- consumer.HandleEvent(ctx, event) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	// Replay must preserve the original row, even with different receipt time
	// or conflicting content. Deduplication uses provider event identity only.
	replay := event
	replay.ReceivedAt = at.Add(time.Hour)
	replay.Type = email.EventFailed
	require.NoError(t, db.Store.EmailCallbackConsumer().HandleEvent(ctx, replay))
	var stored email.CallbackEvent
	require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at FROM trakrf.email_callback_events`).Scan(&stored.Provider, &stored.ProviderEventID, &stored.ProviderMessageID, &stored.Type, &stored.OccurredAt, &stored.ReceivedAt))
	require.Equal(t, event.Provider, stored.Provider)
	require.Equal(t, event.ProviderEventID, stored.ProviderEventID)
	require.Equal(t, event.ProviderMessageID, stored.ProviderMessageID)
	require.Equal(t, event.Type, stored.Type)
	require.True(t, event.OccurredAt.Equal(stored.OccurredAt))
	require.True(t, event.ReceivedAt.Equal(stored.ReceivedAt))
	// Distinct events for the same message, including older ones, all survive.
	for i, kind := range []email.EventType{email.EventFailed, email.EventBounced, email.EventComplained} {
		next := event
		next.ProviderEventID = string(rune('a' + i))
		next.Type = kind
		next.OccurredAt = at.Add(-2 * time.Hour)
		require.NoError(t, consumer.HandleEvent(ctx, next))
	}
	// The provider's bounce/suppression classification is kept verbatim.
	for _, classified := range []email.CallbackEvent{
		{ProviderEventID: "bounce-detail", Type: email.EventBounced, ReasonType: "Permanent", ReasonSubtype: "General"},
		{ProviderEventID: "suppressed-detail", Type: email.EventSuppressed, ReasonType: "OnAccountSuppressionList"},
	} {
		next := event
		next.ProviderEventID, next.Type, next.ReasonType, next.ReasonSubtype = classified.ProviderEventID, classified.Type, classified.ReasonType, classified.ReasonSubtype
		require.NoError(t, consumer.HandleEvent(ctx, next))
		var kind email.EventType
		var reasonType, reasonSubtype *string
		require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT event_type, reason_type, reason_subtype FROM trakrf.email_callback_events WHERE provider_event_id = $1`, next.ProviderEventID).Scan(&kind, &reasonType, &reasonSubtype))
		require.Equal(t, next.Type, kind)
		require.NotNil(t, reasonType)
		require.Equal(t, next.ReasonType, *reasonType)
		if next.ReasonSubtype == "" {
			require.Nil(t, reasonSubtype, "absent detail is stored as NULL")
		} else {
			require.Equal(t, next.ReasonSubtype, *reasonSubtype)
		}
	}
	// Labels are trimmed before they are measured, and blank ones become NULL.
	spaced := event
	spaced.ProviderEventID, spaced.Type = "spaced-detail", email.EventBounced
	spaced.ReasonType, spaced.ReasonSubtype = " "+strings.Repeat("x", 64)+"\n", "\t"
	require.NoError(t, consumer.HandleEvent(ctx, spaced))
	var trimmed string
	var blank *string
	require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT reason_type, reason_subtype FROM trakrf.email_callback_events WHERE provider_event_id = 'spaced-detail'`).Scan(&trimmed, &blank))
	require.Equal(t, strings.Repeat("x", 64), trimmed)
	require.Nil(t, blank)
	var unclassified bool
	require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT reason_type IS NULL AND reason_subtype IS NULL FROM trakrf.email_callback_events WHERE provider_event_id = 'event-1'`).Scan(&unclassified))
	require.True(t, unclassified)
	otherProvider := event
	otherProvider.Provider = "another-provider"
	require.NoError(t, consumer.HandleEvent(ctx, otherProvider))
	var count int
	require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT count(*) FROM trakrf.email_callback_events`).Scan(&count))
	require.Equal(t, 8, count)
	// Canceled writes and real database failures must never acknowledge success.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.EqualError(t, consumer.HandleEvent(canceled, event), "email callback persistence failed")
	_, err := db.AdminPool.Exec(ctx, `REVOKE INSERT ON trakrf.email_callback_events FROM trakrf_test_app`)
	require.NoError(t, err)
	require.EqualError(t, consumer.HandleEvent(ctx, event), "email callback persistence failed")
	_, err = db.AdminPool.Exec(ctx, `GRANT INSERT ON trakrf.email_callback_events TO trakrf_test_app`)
	require.NoError(t, err)
	require.NoError(t, consumer.HandleEvent(ctx, event))
}

func TestEmailCallbackReasonsMigrationRoundTrip(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	exec := func(name string) {
		t.Helper()
		sql, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		_, err = db.AdminPool.Exec(ctx, string(sql))
		require.NoError(t, err)
	}
	insertSuppressed := `INSERT INTO trakrf.email_callback_events (provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at) VALUES ('resend', 'suppressed-roundtrip', 'm', 'suppressed', now(), now())`
	_, err := db.AdminPool.Exec(ctx, insertSuppressed)
	require.NoError(t, err)
	// Down removes suppressed events it cannot represent, then the old CHECK holds.
	exec("000063_email_callback_reasons.down.sql")
	_, err = db.AdminPool.Exec(ctx, insertSuppressed)
	require.Error(t, err)
	exec("000063_email_callback_reasons.up.sql")
	exec("000063_email_callback_reasons.up.sql") // idempotent
	_, err = db.AdminPool.Exec(ctx, insertSuppressed)
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.email_callback_events (provider, provider_event_id, provider_message_id, event_type, occurred_at, received_at, reason_type) VALUES ('resend', 'blank-reason', 'm', 'bounced', now(), now(), ' ')`)
	require.Error(t, err, "blank reason must be NULL instead")
}

func TestEmailCallbackMigrationRoundTrip(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	// Suppressions (000053) and delivery outcomes (000064) reference this
	// table; unwind those first, as
	// migrating down would.
	exec := func(name string) {
		t.Helper()
		sql, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		_, err = db.AdminPool.Exec(ctx, string(sql))
		require.NoError(t, err)
	}
	exec("000064_email_delivery_outcome.down.sql")
	exec("000063_email_callback_reasons.down.sql")
	exec("000053_suppression_source_callback_fks.down.sql")
	exec("000042_email_callback_events.down.sql")
	var absent bool
	require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT to_regclass('trakrf.email_callback_events') IS NULL`).Scan(&absent))
	require.True(t, absent)
	exec("000042_email_callback_events.up.sql")
	exec("000053_suppression_source_callback_fks.up.sql")
	exec("000063_email_callback_reasons.up.sql")
	exec("000064_email_delivery_outcome.up.sql")
	var count int
	require.NoError(t, db.AdminPool.QueryRow(ctx, `SELECT count(*) FROM trakrf.email_callback_events`).Scan(&count))
	require.Zero(t, count)
}
