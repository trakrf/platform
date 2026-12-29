//go:build integration

package storage_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationalert"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/testutil"
)

type alertSeed struct {
	eventID, recipientID, assetID int
	channel                       notificationdelivery.Channel
	payload                       string
	state                         notificationdelivery.State
	sentAt                        time.Time
}

// seedAlert writes one delivery row in state s.state, backdates its
// finalized_at to s.sentAt, and returns its public id.
func seedAlert(t *testing.T, db *testutil.TestDB, orgID int, s alertSeed) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	err := db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		id, _, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID:  fmt.Sprintf("%d|%d|%s", s.eventID, s.recipientID, s.channel),
			Channel:     s.channel,
			State:       notificationdelivery.StatePending,
			EventID:     &s.eventID,
			RecipientID: &s.recipientID,
			AssetID:     &s.assetID,
			Payload:     []byte(s.payload),
		})
		return err
	})
	require.NoError(t, err)
	if s.state != notificationdelivery.StatePending {
		require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, id, s.state, nil, nil))
	}
	if s.state == notificationdelivery.StateDelivered || s.state == notificationdelivery.StatePermanentlyFailed {
		_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.notification_deliveries SET finalized_at = $1 WHERE id = $2`, s.sentAt, id)
		require.NoError(t, err)
	}
	var publicID int64
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT public_id FROM trakrf.notification_deliveries WHERE id = $1`, id).Scan(&publicID))
	require.NotEqual(t, id, publicID)
	return publicID
}

type alertFixture struct {
	orgID                    int
	assetA, assetB           int
	alice, bob               int
	alarmEmail, alarmSMS     int64
	moveEmail                int64
	alarmAt, moveAt, baseNow time.Time
}

// newAlertFixture: asset A's gate alarm at Gate A reached Alice by email and
// Bob by SMS; asset B's move from Row A to Row B reached Alice by email. One
// pending and one failed delivery must never be listed.
func newAlertFixture(t *testing.T, db *testutil.TestDB) alertFixture {
	t.Helper()
	ctx := context.Background()
	f := alertFixture{orgID: testutil.CreateTestAccount(t, db.AdminPool)}
	f.baseNow = time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)

	f.assetA = testutil.CreateTestAsset(t, db.AdminPool, f.orgID, "ALERT-A").ID
	f.assetB = testutil.CreateTestAsset(t, db.AdminPool, f.orgID, "ALERT-B").ID

	loc := func(key, name string) int {
		var id int
		require.NoError(t, db.AdminPool.QueryRow(ctx,
			`INSERT INTO trakrf.locations (org_id, external_key, name) VALUES ($1, $2, $3) RETURNING id`,
			f.orgID, key, name).Scan(&id))
		return id
	}
	gate, rowA, rowB := loc("gate-a", "Gate A"), loc("row-a", "Row A"), loc("row-b", "Row B")

	recipient := func(name, email, phone string) int {
		r, err := db.Store.CreateNotificationRecipient(ctx, f.orgID, notificationrecipient.CreateRecipientRequest{
			Name: name, Email: strPtr(email), Phone: strPtr(phone),
		})
		require.NoError(t, err)
		return r.ID
	}
	f.alice = recipient("Alice", "alice@acme.test", "+15550000001")
	f.bob = recipient("Bob", "bob@acme.test", "+15550000002")

	alarmEvent := testutil.CreateTestNotificationEvent(t, db, f.orgID, f.assetA, "alerts-list")
	_, err := db.AdminPool.Exec(ctx, `UPDATE trakrf.alarm_events SET location_id = $1
		WHERE id = (SELECT alarm_event_id FROM trakrf.notification_events WHERE id = $2)`, gate, alarmEvent)
	require.NoError(t, err)
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT occurred_at FROM trakrf.notification_events WHERE id = $1`, alarmEvent).Scan(&f.alarmAt))

	f.moveAt = f.baseNow.Add(-48 * time.Hour)
	moveEvent := testutil.CreateTestLocationChangeNotificationEvent(t, db, f.orgID, f.assetB, rowB, f.moveAt)
	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.location_changes SET from_location_id = $1
		WHERE id = (SELECT location_change_id FROM trakrf.notification_events WHERE id = $2)`, rowA, moveEvent)
	require.NoError(t, err)

	delivered := notificationdelivery.StateDelivered
	f.alarmEmail = seedAlert(t, db, f.orgID, alertSeed{alarmEvent, f.alice, f.assetA, notificationdelivery.ChannelEmail,
		`{"to":"alice@acme.test","subject":"Alert: Test Asset left the yard","body":"left through Gate A"}`,
		delivered, f.baseNow.Add(-1 * time.Hour)})
	f.alarmSMS = seedAlert(t, db, f.orgID, alertSeed{alarmEvent, f.bob, f.assetA, notificationdelivery.ChannelSMS,
		`{"to":"+15550000002","body":"left through Gate A"}`,
		delivered, f.baseNow.Add(-2 * time.Hour)})
	f.moveEmail = seedAlert(t, db, f.orgID, alertSeed{moveEvent, f.alice, f.assetB, notificationdelivery.ChannelEmail,
		`{"to":"alice@acme.test","subject":"Moved","body":"moved from Row A to Row B"}`,
		delivered, f.baseNow.Add(-47 * time.Hour)})

	seedAlert(t, db, f.orgID, alertSeed{moveEvent, f.bob, f.assetB, notificationdelivery.ChannelEmail,
		`{"to":"bob@acme.test","subject":"Moved","body":"pending"}`,
		notificationdelivery.StatePending, time.Time{}})
	seedAlert(t, db, f.orgID, alertSeed{moveEvent, f.bob, f.assetB, notificationdelivery.ChannelSMS,
		`{"to":"+15550000002","body":"failed"}`,
		notificationdelivery.StatePermanentlyFailed, f.baseNow})
	return f
}

func listAlerts(t *testing.T, db *testutil.TestDB, orgID int, f notificationalert.ListFilter) ([]notificationalert.Alert, int) {
	t.Helper()
	if f.Limit == 0 {
		f.Limit = 20
	}
	alerts, total, err := db.Store.ListNotificationAlerts(context.Background(), orgID, f)
	require.NoError(t, err)
	return alerts, total
}

// alertIDs returns the public id at the end of each alert's id.
func alertIDs(t *testing.T, alerts []notificationalert.Alert) []int64 {
	t.Helper()
	out := make([]int64, 0, len(alerts))
	for _, a := range alerts {
		n, err := strconv.ParseInt(a.ID[strings.LastIndex(a.ID, "-")+1:], 10, 64)
		require.NoError(t, err, a.ID)
		out = append(out, n)
	}
	return out
}

func TestListNotificationAlerts_DeliveredOnlyNewestFirstWithNames(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)

	alerts, total := listAlerts(t, db, f.orgID, notificationalert.ListFilter{})
	require.Equal(t, 3, total)
	require.Equal(t, []int64{f.alarmEmail, f.alarmSMS, f.moveEmail}, alertIDs(t, alerts))

	email := alerts[0]
	require.Equal(t, fmt.Sprintf("alert-20261020T110000Z-alarm-%d", f.alarmEmail), email.ID)
	require.Equal(t, f.assetA, email.AssetID)
	require.Equal(t, "Test Asset", email.AssetName)
	require.Equal(t, "ALERT-A", email.AssetExternalKey)
	require.Equal(t, notificationevent.SourceAlarm, email.Type)
	require.True(t, f.alarmAt.Equal(email.OccurredAt))
	require.True(t, f.baseNow.Add(-1*time.Hour).Equal(email.SentAt))
	require.Equal(t, f.alice, email.RecipientID)
	require.Equal(t, "Alice", email.RecipientName)
	require.Equal(t, notificationdelivery.ChannelEmail, email.Channel)
	require.Equal(t, "Alert: Test Asset left the yard", *email.Subject)
	require.Equal(t, "left through Gate A", email.Body)
	require.Equal(t, map[string]string{"location": "Gate A"}, email.Details)

	require.Nil(t, alerts[1].Subject, "SMS has no subject")
	require.Equal(t, "Bob", alerts[1].RecipientName)

	move := alerts[2]
	require.Equal(t, notificationevent.SourceLocationChange, move.Type)
	require.True(t, f.moveAt.Equal(move.OccurredAt))
	require.Equal(t, map[string]string{"from": "Row A", "to": "Row B"}, move.Details)
}

func TestListNotificationAlerts_Filters(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)
	alarm := notificationevent.SourceAlarm
	sms := notificationdelivery.ChannelSMS
	from := f.baseNow.Add(-3 * time.Hour)
	to := f.baseNow.Add(-90 * time.Minute)

	cases := []struct {
		name   string
		filter notificationalert.ListFilter
		want   []int64
	}{
		{"asset", notificationalert.ListFilter{AssetID: &f.assetB}, []int64{f.moveEmail}},
		{"recipient", notificationalert.ListFilter{RecipientID: &f.alice}, []int64{f.alarmEmail, f.moveEmail}},
		{"type", notificationalert.ListFilter{Type: &alarm}, []int64{f.alarmEmail, f.alarmSMS}},
		{"channel", notificationalert.ListFilter{Channel: &sms}, []int64{f.alarmSMS}},
		{"from", notificationalert.ListFilter{From: &from}, []int64{f.alarmEmail, f.alarmSMS}},
		{"from and to", notificationalert.ListFilter{From: &from, To: &to}, []int64{f.alarmSMS}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			alerts, total := listAlerts(t, db, f.orgID, tc.filter)
			require.Equal(t, tc.want, alertIDs(t, alerts))
			require.Equal(t, len(tc.want), total)
		})
	}
}

// TestListNotificationAlerts_NotDelivered: an email Resend accepted but later
// reported as bounced stays in the list, marked not delivered with the reason.
func TestListNotificationAlerts_NotDelivered(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)
	bouncedAt := f.baseNow.Add(-50 * time.Minute)
	_, err := db.AdminPool.Exec(context.Background(),
		`UPDATE trakrf.notification_deliveries SET outcome = 'bounced', outcome_at = $1 WHERE public_id = $2`, bouncedAt, f.alarmEmail)
	require.NoError(t, err)

	alerts, total := listAlerts(t, db, f.orgID, notificationalert.ListFilter{})
	require.Equal(t, 3, total)
	require.Equal(t, []int64{f.alarmEmail, f.alarmSMS, f.moveEmail}, alertIDs(t, alerts))
	bounced := alerts[0]
	require.Equal(t, notificationalert.StatusNotDelivered, bounced.Status)
	require.NotNil(t, bounced.NotDeliveredReason)
	require.Equal(t, notificationdelivery.OutcomeBounced, *bounced.NotDeliveredReason)
	require.True(t, bouncedAt.Equal(*bounced.NotDeliveredAt))
	require.Equal(t, notificationalert.StatusSent, alerts[1].Status)
	require.Nil(t, alerts[1].NotDeliveredReason)
	require.Nil(t, alerts[1].NotDeliveredAt)

	notDelivered, sent := notificationalert.StatusNotDelivered, notificationalert.StatusSent
	alerts, total = listAlerts(t, db, f.orgID, notificationalert.ListFilter{Status: &notDelivered})
	require.Equal(t, 1, total)
	require.Equal(t, []int64{f.alarmEmail}, alertIDs(t, alerts))
	alerts, total = listAlerts(t, db, f.orgID, notificationalert.ListFilter{Status: &sent})
	require.Equal(t, 2, total)
	require.Equal(t, []int64{f.alarmSMS, f.moveEmail}, alertIDs(t, alerts))
}

// An email marked as spam did arrive: it stays sent, with the complaint's time.
func TestListNotificationAlerts_MarkedAsSpamIsSent(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)
	markedAt := f.baseNow.Add(-50 * time.Minute)
	_, err := db.AdminPool.Exec(context.Background(),
		`UPDATE trakrf.notification_deliveries SET outcome = 'complained', outcome_at = $1 WHERE public_id = $2`, markedAt, f.alarmEmail)
	require.NoError(t, err)

	notDelivered, sent := notificationalert.StatusNotDelivered, notificationalert.StatusSent
	alerts, total := listAlerts(t, db, f.orgID, notificationalert.ListFilter{Status: &notDelivered})
	require.Zero(t, total)
	require.Empty(t, alerts)
	alerts, total = listAlerts(t, db, f.orgID, notificationalert.ListFilter{Status: &sent})
	require.Equal(t, 3, total)
	require.Equal(t, []int64{f.alarmEmail, f.alarmSMS, f.moveEmail}, alertIDs(t, alerts))
	require.Equal(t, notificationalert.StatusSent, alerts[0].Status)
	require.Nil(t, alerts[0].NotDeliveredReason)
	require.Nil(t, alerts[0].NotDeliveredAt)
	require.NotNil(t, alerts[0].MarkedAsSpamAt)
	require.True(t, markedAt.Equal(*alerts[0].MarkedAsSpamAt))
	require.Nil(t, alerts[1].MarkedAsSpamAt)
}

func TestListNotificationAlerts_PagesKeepTheTotal(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)

	alerts, total := listAlerts(t, db, f.orgID, notificationalert.ListFilter{Limit: 2, Offset: 2})
	require.Equal(t, 3, total)
	require.Equal(t, []int64{f.moveEmail}, alertIDs(t, alerts))

	alerts, total = listAlerts(t, db, f.orgID, notificationalert.ListFilter{Limit: 2, Offset: 10})
	require.Equal(t, 3, total, "a page past the end still reports the total")
	require.Empty(t, alerts)
	require.NotNil(t, alerts, "an empty page encodes as [], not null")
}

func TestListNotificationAlerts_OrgIsolation(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	newAlertFixture(t, db)
	otherOrgID := createOrg(t, db.AdminPool, "Alerts Org B", "alerts-org-b")

	alerts, total := listAlerts(t, db, otherOrgID, notificationalert.ListFilter{})
	require.Zero(t, total)
	require.Empty(t, alerts)
}

func TestListNotificationAlerts_SoftDeletedNamesStillResolve(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)
	ctx := context.Background()

	for _, q := range []string{
		`UPDATE trakrf.assets SET deleted_at = now() WHERE org_id = $1`,
		`UPDATE trakrf.notification_recipients SET deleted_at = now() WHERE org_id = $1`,
		`UPDATE trakrf.locations SET deleted_at = now() WHERE org_id = $1`,
	} {
		_, err := db.AdminPool.Exec(ctx, q, f.orgID)
		require.NoError(t, err)
	}

	alerts, total := listAlerts(t, db, f.orgID, notificationalert.ListFilter{})
	require.Equal(t, 3, total)
	require.Equal(t, "Test Asset", alerts[0].AssetName)
	require.Equal(t, "Alice", alerts[0].RecipientName)
	require.Equal(t, map[string]string{"location": "Gate A"}, alerts[0].Details)
	require.Equal(t, map[string]string{"from": "Row A", "to": "Row B"}, alerts[2].Details)
}

func TestListNotificationAlerts_PublicIDsAreNotTheSequence(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newAlertFixture(t, db)

	var internal []int64
	rows, err := db.AdminPool.Query(context.Background(),
		`SELECT id FROM trakrf.notification_deliveries WHERE org_id = $1`, f.orgID)
	require.NoError(t, err)
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		internal = append(internal, id)
	}
	require.NoError(t, rows.Err())

	alerts, _ := listAlerts(t, db, f.orgID, notificationalert.ListFilter{})
	for _, a := range alerts {
		require.NotContains(t, internal, alertIDs(t, []notificationalert.Alert{a})[0])
	}
}

// An in-app alert goes to an org member, not a contact, so the org's list of
// sent alerts leaves it out, filtered or not.
func TestListNotificationAlerts_ExcludesInApp(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newAlertFixture(t, db)

	byAsset := notificationalert.ListFilter{AssetID: &f.assetA}
	allBefore, totalBefore := listAlerts(t, db, f.orgID, notificationalert.ListFilter{})
	assetBefore, assetTotalBefore := listAlerts(t, db, f.orgID, byAsset)

	var eventID int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT event_id FROM trakrf.notification_deliveries WHERE public_id = $1`, f.alarmEmail).Scan(&eventID))
	userID := createDeliveryMember(t, db, f.orgID, "alerts-inapp-member@acme.test")

	var id int64
	err := db.Store.WithOrgTx(ctx, f.orgID, func(tx pgx.Tx) error {
		var err error
		id, _, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, f.orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: fmt.Sprintf("%d|member-%d|in_app", eventID, userID),
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			EventID:    &eventID,
			AssetID:    &f.assetA,
			UserID:     &userID,
			Payload:    []byte(`{"subject":"Alert: Test Asset left the yard","body":"left through Gate A"}`),
		})
		return err
	})
	require.NoError(t, err)
	require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, f.orgID, id, notificationdelivery.StateDelivered, nil, nil))
	// Newest of all, so it would head the list if it were listed.
	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.notification_deliveries SET finalized_at = $1 WHERE id = $2`, f.baseNow, id)
	require.NoError(t, err)

	allAfter, totalAfter := listAlerts(t, db, f.orgID, notificationalert.ListFilter{})
	require.Equal(t, totalBefore, totalAfter)
	require.Equal(t, alertIDs(t, allBefore), alertIDs(t, allAfter))

	assetAfter, assetTotalAfter := listAlerts(t, db, f.orgID, byAsset)
	require.Equal(t, assetTotalBefore, assetTotalAfter)
	require.Equal(t, alertIDs(t, assetBefore), alertIDs(t, assetAfter))
	require.Equal(t, []int64{f.alarmEmail, f.alarmSMS}, alertIDs(t, assetAfter))
}
