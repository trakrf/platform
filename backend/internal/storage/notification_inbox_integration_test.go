//go:build integration

package storage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/models/notificationinbox"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/testutil"
)

type inboxSeed struct {
	userID, eventID, assetID int
	key                      string
	state                    notificationdelivery.State
	sentAt                   time.Time
	payload                  string // "" means {"title","body"} derived from key
}

// seedInbox writes one in-app delivery in state s.state, backdates a finished
// row's finalized_at to s.sentAt, and returns its public id.
func seedInbox(t *testing.T, db *testutil.TestDB, orgID int, s inboxSeed) int64 {
	t.Helper()
	ctx := context.Background()
	payload := s.payload
	if payload == "" {
		payload = fmt.Sprintf(`{"title":"title %s","body":"body %s"}`, s.key, s.key)
	}
	var id int64
	require.NoError(t, db.Store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		id, _, err = db.Store.InsertNotificationDeliveryIfAbsentTx(ctx, tx, orgID, notificationdelivery.NotificationDelivery{
			DeliveryID: s.key,
			Channel:    notificationdelivery.ChannelInApp,
			State:      notificationdelivery.StatePending,
			EventID:    &s.eventID,
			AssetID:    &s.assetID,
			UserID:     &s.userID,
			Payload:    []byte(payload),
		})
		return err
	}))
	if s.state != notificationdelivery.StatePending {
		require.NoError(t, db.Store.UpdateNotificationDeliveryState(ctx, orgID, id, s.state, nil, nil))
		_, err := db.AdminPool.Exec(ctx, `UPDATE trakrf.notification_deliveries SET finalized_at = $1 WHERE id = $2`, s.sentAt, id)
		require.NoError(t, err)
	}
	var publicID int64
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`SELECT public_id FROM trakrf.notification_deliveries WHERE id = $1`, id).Scan(&publicID))
	return publicID
}

type inboxFixture struct {
	orgA, orgB         int
	u, v               int // members of org A; u is also a member of org B
	asset              int
	assetName          string
	alarmEvent, moveEv int
	assetB, eventB     int
	base               time.Time
}

func newInboxFixture(t *testing.T, db *testutil.TestDB) inboxFixture {
	t.Helper()
	ctx := context.Background()
	f := inboxFixture{orgA: testutil.CreateTestAccount(t, db.AdminPool)}
	f.base = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	a := testutil.CreateTestAsset(t, db.AdminPool, f.orgA, "INBOX-A")
	f.asset, f.assetName = a.ID, a.Name
	f.u = createDeliveryMember(t, db, f.orgA, "inbox-u@acme.test")
	f.v = createDeliveryMember(t, db, f.orgA, "inbox-v@acme.test")
	f.alarmEvent = testutil.CreateTestNotificationEvent(t, db, f.orgA, f.asset, "inbox-a")
	var yard int
	require.NoError(t, db.AdminPool.QueryRow(ctx,
		`INSERT INTO trakrf.locations (org_id, external_key, name) VALUES ($1, 'yard', 'Yard') RETURNING id`,
		f.orgA).Scan(&yard))
	f.moveEv = testutil.CreateTestLocationChangeNotificationEvent(t, db, f.orgA, f.asset, yard, f.base)

	f.orgB = createOrg(t, db.AdminPool, "Inbox Org B", "inbox-org-b")
	_, err := db.AdminPool.Exec(ctx,
		`INSERT INTO trakrf.org_users (org_id, user_id, role) VALUES ($1, $2, 'viewer')`, f.orgB, f.u)
	require.NoError(t, err)
	f.assetB = testutil.CreateTestAsset(t, db.AdminPool, f.orgB, "INBOX-B").ID
	f.eventB = testutil.CreateTestNotificationEvent(t, db, f.orgB, f.assetB, "inbox-b")
	return f
}

func listInbox(t *testing.T, db *testutil.TestDB, orgID, userID, limit, offset int) ([]notificationinbox.Item, int, int) {
	t.Helper()
	items, total, unread, err := db.Store.ListNotificationInbox(context.Background(), orgID, userID, limit, offset)
	require.NoError(t, err)
	require.NotNil(t, items, "an empty page encodes as [], not null")
	return items, total, unread
}

func inboxIDs(items []notificationinbox.Item) []int64 {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

func viewedAt(t *testing.T, db *testutil.TestDB, publicID int64) *time.Time {
	t.Helper()
	var at *time.Time
	require.NoError(t, db.AdminPool.QueryRow(context.Background(),
		`SELECT viewed_at FROM trakrf.notification_deliveries WHERE public_id = $1`, publicID).Scan(&at))
	return at
}

func TestNotificationInbox_OwnDeliveredRowsNewestFirst(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	delivered := notificationdelivery.StateDelivered

	older := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "u-alarm", delivered, f.base, ""})
	newer := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.moveEv, f.asset, "u-move", delivered, f.base.Add(time.Minute), ""})
	seedInbox(t, db, f.orgA, inboxSeed{f.u, f.moveEv, f.asset, "u-pending", notificationdelivery.StatePending, f.base, ""})
	seedInbox(t, db, f.orgA, inboxSeed{f.u, f.moveEv, f.asset, "u-failed", notificationdelivery.StatePermanentlyFailed, f.base, ""})
	seedInbox(t, db, f.orgA, inboxSeed{f.v, f.alarmEvent, f.asset, "v-alarm", delivered, f.base.Add(2 * time.Minute), ""})

	// An email delivery on the same event is history, not anyone's inbox.
	r, err := db.Store.CreateNotificationRecipient(ctx, f.orgA, notificationrecipient.CreateRecipientRequest{
		Name: "Contact", Email: strPtr("contact@acme.test"),
	})
	require.NoError(t, err)
	seedAlert(t, db, f.orgA, alertSeed{f.alarmEvent, r.ID, f.asset, notificationdelivery.ChannelEmail,
		`{"subject":"s","body":"b"}`, delivered, f.base.Add(3 * time.Minute)})

	items, total, unread := listInbox(t, db, f.orgA, f.u, 20, 0)
	require.Equal(t, []int64{newer, older}, inboxIDs(items))
	require.Equal(t, 2, total)
	require.Equal(t, 2, unread)

	got := items[0]
	require.Equal(t, f.asset, got.AssetID)
	require.Equal(t, f.assetName, got.AssetName)
	require.Equal(t, notificationevent.SourceLocationChange, got.Type)
	require.Equal(t, "title u-move", got.Title)
	require.Equal(t, "body u-move", got.Body)
	require.True(t, got.SentAt.Equal(f.base.Add(time.Minute)), "sent_at is the delivered time")
	require.Nil(t, got.ViewedAt)
	require.Equal(t, notificationevent.SourceAlarm, items[1].Type)
}

func TestNotificationInbox_PagesKeepTotalAndUnread(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newInboxFixture(t, db)
	var ids []int64
	for i := 0; i < 3; i++ {
		ids = append(ids, seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset,
			fmt.Sprintf("page-%d", i), notificationdelivery.StateDelivered, f.base.Add(time.Duration(i) * time.Minute), ""}))
	}
	_, err := db.Store.MarkNotificationInboxItemViewed(context.Background(), f.orgA, f.u, ids[0])
	require.NoError(t, err)

	items, total, unread := listInbox(t, db, f.orgA, f.u, 2, 2)
	require.Equal(t, []int64{ids[0]}, inboxIDs(items))
	require.NotNil(t, items[0].ViewedAt)
	require.Equal(t, 3, total)
	require.Equal(t, 2, unread)

	items, total, unread = listInbox(t, db, f.orgA, f.u, 2, 4)
	require.Empty(t, items)
	require.Equal(t, 3, total)
	require.Equal(t, 2, unread)
}

func TestNotificationInbox_CrossOrgIsolation(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	inA := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "u-in-a", notificationdelivery.StateDelivered, f.base, ""})
	inB := seedInbox(t, db, f.orgB, inboxSeed{f.u, f.eventB, f.assetB, "u-in-b", notificationdelivery.StateDelivered, f.base, ""})

	items, total, unread := listInbox(t, db, f.orgA, f.u, 20, 0)
	require.Equal(t, []int64{inA}, inboxIDs(items))
	require.Equal(t, 1, total)
	require.Equal(t, 1, unread)
	items, _, _ = listInbox(t, db, f.orgB, f.u, 20, 0)
	require.Equal(t, []int64{inB}, inboxIDs(items))

	_, err := db.Store.MarkNotificationInboxItemViewed(ctx, f.orgA, f.u, inB)
	require.ErrorIs(t, err, notificationinbox.ErrItemNotFound)
	n, err := db.Store.MarkAllNotificationInboxViewed(ctx, f.orgA, f.u)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Nil(t, viewedAt(t, db, inB), "marking in org A leaves the member's org B alerts unread")
	require.NotNil(t, viewedAt(t, db, inA))
}

func TestNotificationInbox_CrossMemberIsolation(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	forU := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "u-own", notificationdelivery.StateDelivered, f.base, ""})
	forV := seedInbox(t, db, f.orgA, inboxSeed{f.v, f.alarmEvent, f.asset, "v-own", notificationdelivery.StateDelivered, f.base, ""})

	_, err := db.Store.MarkNotificationInboxItemViewed(ctx, f.orgA, f.u, forV)
	require.ErrorIs(t, err, notificationinbox.ErrItemNotFound)
	require.Nil(t, viewedAt(t, db, forV))

	n, err := db.Store.MarkAllNotificationInboxViewed(ctx, f.orgA, f.u)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NotNil(t, viewedAt(t, db, forU))
	require.Nil(t, viewedAt(t, db, forV), "one member's view-all leaves another's alerts unread")

	items, _, unread := listInbox(t, db, f.orgA, f.v, 20, 0)
	require.Equal(t, []int64{forV}, inboxIDs(items))
	require.Equal(t, 1, unread)
}

func TestNotificationInbox_ViewIsIdempotent(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	id := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "idem", notificationdelivery.StateDelivered, f.base, ""})

	changed, err := db.Store.MarkNotificationInboxItemViewed(ctx, f.orgA, f.u, id)
	require.NoError(t, err)
	require.True(t, changed)
	first := viewedAt(t, db, id)
	require.NotNil(t, first)

	changed, err = db.Store.MarkNotificationInboxItemViewed(ctx, f.orgA, f.u, id)
	require.NoError(t, err)
	require.False(t, changed)
	require.True(t, first.Equal(*viewedAt(t, db, id)), "the first view time is kept")

	_, _, unread := listInbox(t, db, f.orgA, f.u, 20, 0)
	require.Zero(t, unread)
}

func TestNotificationInbox_ViewRefusesNonInboxRows(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	pending := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "pending", notificationdelivery.StatePending, f.base, ""})
	r, err := db.Store.CreateNotificationRecipient(ctx, f.orgA, notificationrecipient.CreateRecipientRequest{
		Name: "Contact", Email: strPtr("refuse@acme.test"),
	})
	require.NoError(t, err)
	email := seedAlert(t, db, f.orgA, alertSeed{f.alarmEvent, r.ID, f.asset, notificationdelivery.ChannelEmail,
		`{"subject":"s","body":"b"}`, notificationdelivery.StateDelivered, f.base})

	for name, id := range map[string]int64{"pending in-app": pending, "email": email, "unknown": 1} {
		_, err := db.Store.MarkNotificationInboxItemViewed(ctx, f.orgA, f.u, id)
		require.ErrorIs(t, err, notificationinbox.ErrItemNotFound, name)
	}
	require.Nil(t, viewedAt(t, db, pending))
}

func TestNotificationInbox_ViewAllMarksOnlyUnreadOwn(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	read := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "read", notificationdelivery.StateDelivered, f.base, ""})
	seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "unread-1", notificationdelivery.StateDelivered, f.base, ""})
	seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "unread-2", notificationdelivery.StateDelivered, f.base, ""})
	pending := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "pending", notificationdelivery.StatePending, f.base, ""})

	_, err := db.Store.MarkNotificationInboxItemViewed(ctx, f.orgA, f.u, read)
	require.NoError(t, err)
	readAt := viewedAt(t, db, read)

	n, err := db.Store.MarkAllNotificationInboxViewed(ctx, f.orgA, f.u)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.True(t, readAt.Equal(*viewedAt(t, db, read)), "an alert already viewed keeps its time")
	require.Nil(t, viewedAt(t, db, pending), "only delivered alerts are marked")

	n, err = db.Store.MarkAllNotificationInboxViewed(ctx, f.orgA, f.u)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestNotificationInbox_TitleAndBodyDefaultEmpty(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	f := newInboxFixture(t, db)
	seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "bare", notificationdelivery.StateDelivered, f.base, `{}`})

	items, _, _ := listInbox(t, db, f.orgA, f.u, 20, 0)
	require.Len(t, items, 1)
	require.Equal(t, "", items[0].Title)
	require.Equal(t, "", items[0].Body)
}

// An asset with alerts is soft-deleted, never removed: the delivery's
// foreign key refuses a hard delete, so the inbox can join the asset for its
// name without losing rows. A soft-deleted asset keeps its name.
func TestNotificationInbox_DeletedAssetStillListed(t *testing.T) {
	db := testutil.SetupTestDBFull(t)
	ctx := context.Background()
	f := newInboxFixture(t, db)
	id := seedInbox(t, db, f.orgA, inboxSeed{f.u, f.alarmEvent, f.asset, "deleted-asset", notificationdelivery.StateDelivered, f.base, ""})

	_, err := db.AdminPool.Exec(ctx, `DELETE FROM trakrf.assets WHERE id = $1`, f.asset)
	requireSQLState(t, err, sqlStateForeignKey, "an asset with alerts cannot be hard-deleted")

	_, err = db.AdminPool.Exec(ctx, `UPDATE trakrf.assets SET deleted_at = now() WHERE id = $1`, f.asset)
	require.NoError(t, err)
	items, total, _ := listInbox(t, db, f.orgA, f.u, 20, 0)
	require.Equal(t, []int64{id}, inboxIDs(items))
	require.Equal(t, 1, total)
	require.Equal(t, f.assetName, items[0].AssetName)
}
