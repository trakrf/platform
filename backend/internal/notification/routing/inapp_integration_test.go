//go:build integration

package routing_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationalert"
	"github.com/trakrf/platform/backend/internal/notification/routing"
)

// member adds a user to the fixture's org with the given membership status
// and returns the user's id.
func (f *plannerFixture) member(t *testing.T, status string) int {
	t.Helper()
	ctx := context.Background()
	var userID int
	require.NoError(t, f.db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.users (email, name, password_hash) VALUES ($1, $1, 'hash') RETURNING id`,
		fmt.Sprintf("member%d-%d@acme.test", f.orgID, f.seq)).Scan(&userID))
	f.seq++
	_, err := f.db.AdminPool.Exec(ctx,
		`INSERT INTO trakrf.org_users (org_id, user_id, role, status) VALUES ($1, $2, 'viewer', $3)`,
		f.orgID, userID, status)
	require.NoError(t, err)
	return userID
}

// inAppRows counts this org's in-app deliveries.
func (f *plannerFixture) inAppRows(t *testing.T) int {
	t.Helper()
	return f.count(t, `SELECT count(*) FROM trakrf.notification_deliveries WHERE org_id = $1 AND channel = 'in_app'`, f.orgID)
}

func TestPlan_InAppAlertForEveryActiveMember(t *testing.T) {
	_, f := newPlannerDB(t)
	f.subscribeEmails(t, 1)
	first, second := f.member(t, "active"), f.member(t, "active")
	f.member(t, "inactive")
	alarmID := f.alarm(t)

	res, err := f.planner(t, f.realJobs(t)).Plan(context.Background(), alarmTrigger(f, alarmID))
	require.NoError(t, err)
	require.Len(t, res.Members, 2)
	require.ElementsMatch(t, []int{first, second}, []int{res.Members[0].UserID, res.Members[1].UserID})

	var eventID int
	require.NoError(t, f.db.AdminPool.QueryRow(context.Background(),
		`SELECT id FROM trakrf.notification_events WHERE org_id = $1`, f.orgID).Scan(&eventID))
	require.Equal(t, 1, f.count(t, `SELECT count(*) FROM trakrf.notification_deliveries
		WHERE org_id = $1 AND channel = 'email'`, f.orgID))
	require.Equal(t, 2, f.inAppRows(t))
	require.Equal(t, 2, f.count(t, `
		SELECT count(*) FROM trakrf.notification_deliveries
		WHERE org_id = $1 AND channel = 'in_app' AND state = 'pending'
		  AND user_id IN ($2, $3) AND recipient_id IS NULL
		  AND event_id = $4 AND asset_id = $5 AND river_job_id IS NOT NULL
		  AND payload->>'title' <> '' AND payload->>'body' <> ''
		  AND payload - 'title' - 'body' = '{}'::jsonb`,
		f.orgID, first, second, eventID, f.assetID), "each row names the member, the event and the asset; payload is title and body")
	require.Equal(t, 3, f.jobs(t, deliveryKind))
}

func TestPlan_InAppAlertWhenEveryContactIsSkipped(t *testing.T) {
	db, f := newPlannerDB(t)
	recipient := f.subscribe(t, "email", "inactive@acme.test", "")
	_, err := db.AdminPool.Exec(context.Background(),
		`UPDATE trakrf.notification_recipients SET is_active = false WHERE id = $1`, recipient)
	require.NoError(t, err)
	m := f.member(t, "active")
	alarmID := f.alarm(t)

	res, err := f.planner(t, f.realJobs(t)).Plan(context.Background(), alarmTrigger(f, alarmID))
	require.NoError(t, err)
	require.Equal(t, routing.OutcomeSkippedInactive, res.Recipients[0].Outcome)
	require.Len(t, res.Members, 1)
	require.Equal(t, m, res.Members[0].UserID)
	require.Equal(t, 1, f.deliveries(t))
	require.Equal(t, 1, f.inAppRows(t))
}

func TestPlan_NoInAppAlertWithoutSubscribers(t *testing.T) {
	_, f := newPlannerDB(t)
	f.member(t, "active")
	alarmID := f.alarm(t)

	res, err := f.planner(t, f.realJobs(t)).Plan(context.Background(), alarmTrigger(f, alarmID))
	require.NoError(t, err)
	require.Equal(t, routing.OutcomeSkippedNoSubscribers, res.Outcome)
	require.Equal(t, 1, f.events(t, "alarm"))
	require.Zero(t, f.deliveries(t))
}

func TestPlan_ReplanningAddsNoInAppAlert(t *testing.T) {
	_, f := newPlannerDB(t)
	f.subscribeEmails(t, 1)
	f.member(t, "active")
	alarmID := f.alarm(t)
	p := f.planner(t, f.realJobs(t))

	_, err := p.Plan(context.Background(), alarmTrigger(f, alarmID))
	require.NoError(t, err)
	res, err := p.Plan(context.Background(), alarmTrigger(f, alarmID))
	require.NoError(t, err)
	require.Equal(t, routing.OutcomeDuplicate, res.Outcome)
	require.Equal(t, 1, f.inAppRows(t))
	require.Equal(t, 2, f.jobs(t, deliveryKind))
}

func TestPlan_RemovedMemberIsNotAlertedButKeepsEarlierAlerts(t *testing.T) {
	db, f := newPlannerDB(t)
	ctx := context.Background()
	f.subscribeEmails(t, 1)
	stays, leaves := f.member(t, "active"), f.member(t, "active")
	p := f.planner(t, f.realJobs(t))

	_, err := p.Plan(ctx, alarmTrigger(f, f.alarm(t)))
	require.NoError(t, err)
	require.NoError(t, db.Store.RemoveMember(ctx, f.orgID, leaves))
	res, err := p.Plan(ctx, alarmTrigger(f, f.alarm(t)))
	require.NoError(t, err)

	require.Len(t, res.Members, 1)
	require.Equal(t, stays, res.Members[0].UserID)
	require.Equal(t, 1, f.count(t, `SELECT count(*) FROM trakrf.notification_deliveries
		WHERE org_id = $1 AND user_id = $2`, f.orgID, leaves), "the alert sent before removal is kept")
	require.Equal(t, 3, f.inAppRows(t))
}

func TestPlan_FailedMemberJobWritesNothing(t *testing.T) {
	_, f := newPlannerDB(t)
	f.subscribeEmails(t, 1)
	f.member(t, "active")
	alarmID := f.alarm(t)

	// The email's job is the first insert, the member's the second.
	jobs := &failingJobs{inner: f.realJobs(t), failOn: 2}
	_, err := f.planner(t, jobs).Plan(context.Background(), alarmTrigger(f, alarmID))
	require.Error(t, err)
	f.assertNothingWritten(t)
}

func TestPlan_InAppAlertsStayOutOfTheAlertsList(t *testing.T) {
	db, f := newPlannerDB(t)
	ctx := context.Background()
	f.subscribeEmails(t, 1)
	f.member(t, "active")
	_, err := f.planner(t, f.realJobs(t)).Plan(ctx, alarmTrigger(f, f.alarm(t)))
	require.NoError(t, err)
	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.notification_deliveries
		SET state = 'delivered', finalized_at = now() WHERE org_id = $1`, f.orgID)
	require.NoError(t, err)

	alerts, total, err := db.Store.ListNotificationAlerts(ctx, f.orgID, notificationalert.ListFilter{Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, alerts, 1)
	require.Equal(t, "email", string(alerts[0].Channel))
}
