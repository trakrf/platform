//go:build integration

package serve

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/models/scandevice"
	"github.com/trakrf/platform/backend/internal/notification/email"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
	"github.com/trakrf/platform/backend/internal/notification/routing"
	"github.com/trakrf/platform/backend/internal/notification/unsubscribe"
	"github.com/trakrf/platform/backend/internal/testutil"
)

type fakeEmailSender struct{}

func (fakeEmailSender) SendEmail(context.Context, email.Command) (email.Submission, error) {
	return email.Submission{ProviderMessageID: "fake"}, nil
}

func deliveryDeps(db *testutil.TestDB, reg prometheus.Registerer) notificationDeliveryDeps {
	return notificationDeliveryDeps{
		Store: db.Store, Pool: db.AppPool, Routing: routing.Config{PhoneRegion: "US"},
		Registry: reg, Log: zerolog.Nop(),
	}
}

func TestNotificationDelivery_BootsWithOneSetOfOutboxMetrics(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	reg := prometheus.NewRegistry()
	rt, _, err := newNotificationDelivery(deliveryDeps(db, reg))
	require.NoError(t, err)
	require.NoError(t, rt.Start(context.Background()))
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, rt.Stop(stopCtx))

	_, err = outbox.NewMetrics(reg)
	require.Error(t, err, "outbox metrics must already be registered, exactly once")
}

func TestNotificationDelivery_SurvivesStartContextCancel(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	rt, _, err := newNotificationDelivery(deliveryDeps(db, prometheus.NewRegistry()))
	require.NoError(t, err)
	startCtx, cancelStart := context.WithCancel(context.Background())
	require.NoError(t, rt.Start(context.WithoutCancel(startCtx)))
	cancelStart()
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, rt.Stop(stopCtx))
}

func TestNotificationDelivery_BuildsWithEmailAndNoSMS(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	d := deliveryDeps(db, prometheus.NewRegistry())
	d.Email = fakeEmailSender{}
	links, err := unsubscribe.NewLinks("https://app.example.test", "serve-unsubscribe-secret-0123456789abcdef")
	require.NoError(t, err)
	d.Unsubscribe = links
	rt, _, err := newNotificationDelivery(d)
	require.NoError(t, err)
	require.NotNil(t, rt)
	require.NotNil(t, rt.Client)
}

func TestNotificationDelivery_EmailWithoutUnsubscribeLinksFails(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	d := deliveryDeps(db, prometheus.NewRegistry())
	d.Email = fakeEmailSender{}
	_, _, err := newNotificationDelivery(d)
	require.Error(t, err, "every alert email needs an unsubscribe link")
}

func TestNotificationDelivery_SecondBuildOnSameRegistryFails(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	reg := prometheus.NewRegistry()
	_, _, err := newNotificationDelivery(deliveryDeps(db, reg))
	require.NoError(t, err)
	_, _, err = newNotificationDelivery(deliveryDeps(db, reg))
	require.Error(t, err, "a second build on the same registry must fail")
}

func TestNotificationDelivery_RuntimeRunsTriggerWorker(t *testing.T) {
	ctx := context.Background()
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	rt, inserter, err := newNotificationDelivery(deliveryDeps(db, prometheus.NewRegistry()))
	require.NoError(t, err)
	require.NoError(t, rt.Start(context.Background()))
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Stop(stopCtx)
	})

	// A real alarm with no subscribers: the planner loads it and queues nothing.
	_, alarmID := seedServeAlarm(t, db, orgID)
	trigger := routing.Trigger{OrgID: orgID, Source: notificationevent.SourceAlarm, SourceID: alarmID}
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := routing.EnqueueTriggerTx(ctx, tx, inserter, trigger)
		return err
	}))

	require.Eventually(t, func() bool {
		var state string
		err := db.AdminPool.QueryRow(ctx,
			`SELECT state FROM trakrf.river_job WHERE kind = $1`, routing.TriggerJobArgs{}.Kind()).Scan(&state)
		return err == nil && state == "completed"
	}, 15*time.Second, 100*time.Millisecond, "the runtime must run the trigger job to completion")
}

// seedServeAlarm inserts an asset, a reader and an alarm for the asset with
// no notification event, and returns the asset and alarm ids.
func seedServeAlarm(t *testing.T, db *testutil.TestDB, orgID int) (int, int) {
	t.Helper()
	ctx := context.Background()
	asset := testutil.CreateTestAsset(t, db.AdminPool, orgID, "ASSET-SERVE-RUNTIME")
	topic := "trakrf.id/serve-runtime/reads"
	dev, err := db.Store.CreateScanDevice(ctx, orgID, scandevice.CreateScanDeviceRequest{
		Name: "Reader serve runtime", Type: scandevice.DeviceTypeCS463, PublishTopic: &topic,
	})
	require.NoError(t, err)
	var scanPointID, alarmID int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT id FROM trakrf.scan_points WHERE org_id = $1 AND scan_device_id = $2 AND antenna_port = 1`,
		orgID, dev.ID).Scan(&scanPointID))
	require.NoError(t, db.AdminPool.QueryRow(ctx, `
		INSERT INTO trakrf.alarm_events (org_id, asset_id, scan_point_id, epc)
		VALUES ($1, $2, $3, 'E2801160600003') RETURNING id`,
		orgID, asset.ID, scanPointID).Scan(&alarmID))
	return asset.ID, alarmID
}

// The runtime delivers a member's in-app alert with no provider. Email is
// disabled here, so the subscriber's email fails, which must not stop the
// member's alert.
func TestNotificationDelivery_RuntimeDeliversInAppAlerts(t *testing.T) {
	ctx := context.Background()
	db := testutil.SetupTestDBFull(t)
	orgID := testutil.CreateTestAccount(t, db.AdminPool)
	rt, inserter, err := newNotificationDelivery(deliveryDeps(db, prometheus.NewRegistry()))
	require.NoError(t, err)
	require.NoError(t, rt.Start(ctx))
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Stop(stopCtx)
	})

	assetID, alarmID := seedServeAlarm(t, db, orgID)
	addr := "ops@acme.test"
	recipient, err := db.Store.CreateNotificationRecipient(ctx, orgID, notificationrecipient.CreateRecipientRequest{Name: "Ops", Email: &addr})
	require.NoError(t, err)
	_, _, err = db.Store.CreateAssetNotificationSubscription(ctx, orgID, assetID, recipient.ID, notificationrecipient.ChannelEmail)
	require.NoError(t, err)
	var userID int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.users (email, name, password_hash) VALUES ('member@acme.test', 'Member', 'hash') RETURNING id`).Scan(&userID))
	_, err = db.AdminPool.Exec(ctx, `INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'viewer')`, orgID, userID)
	require.NoError(t, err)

	trigger := routing.Trigger{OrgID: orgID, Source: notificationevent.SourceAlarm, SourceID: alarmID}
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := routing.EnqueueTriggerTx(ctx, tx, inserter, trigger)
		return err
	}))

	require.Eventually(t, func() bool {
		var n int
		err := db.AdminPool.QueryRow(ctx, `
			SELECT count(*) FROM trakrf.notification_deliveries
			WHERE org_id = $1 AND channel = 'in_app' AND user_id = $2 AND state = 'delivered'
			  AND finalized_at IS NOT NULL AND provider_message_id IS NULL
			  AND event_id IS NOT NULL AND asset_id = $3`,
			orgID, userID, assetID).Scan(&n)
		return err == nil && n == 1
	}, 15*time.Second, 100*time.Millisecond, "the member's in-app alert must be delivered")
}

func TestStopOnce_StopsAndReportsOnce(t *testing.T) {
	calls, reports := 0, 0
	boom := errors.New("boom")
	stop := stopOnce(func(context.Context) error { calls++; return boom }, func(err error) {
		require.ErrorIs(t, err, boom)
		reports++
	})
	stop(context.Background())
	stop(context.Background())
	require.Equal(t, 1, calls)
	require.Equal(t, 1, reports)
}
