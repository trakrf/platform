package routing

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/storage"
)

// inAppDeliveries returns the in-app rows the fake store was asked to write.
func inAppDeliveries(h *harness) []notificationdelivery.NotificationDelivery {
	var out []notificationdelivery.NotificationDelivery
	for _, d := range h.store.deliveries {
		if d.Channel == notificationdelivery.ChannelInApp {
			out = append(out, d)
		}
	}
	return out
}

func TestPlan_EveryActiveMemberGetsAnInAppAlert(t *testing.T) {
	h := newHarness(t, nil)
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
	h.store.members = []int{31, 32}

	res, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.NoError(t, err)

	require.Len(t, h.store.deliveries, 3, "one email, then one in-app alert per member")
	assert.Equal(t, notificationdelivery.ChannelEmail, h.store.deliveries[0].Channel)
	inApp := inAppDeliveries(h)
	require.Len(t, inApp, 2)
	for i, uid := range []int{31, 32} {
		d := inApp[i]
		require.NotNil(t, d.UserID)
		assert.Equal(t, uid, *d.UserID)
		assert.Nil(t, d.RecipientID, "an in-app alert targets a member, not a contact")
		require.NotNil(t, d.EventID)
		assert.Equal(t, 500, *d.EventID)
		require.NotNil(t, d.AssetID)
		assert.Equal(t, 7, *d.AssetID)
		assert.Equal(t, deliveryID(500, uid, notificationdelivery.ChannelInApp), d.DeliveryID)
		assert.NotEqual(t, h.store.deliveries[0].DeliveryID, d.DeliveryID)
	}

	require.Len(t, res.Members, 2)
	assert.Equal(t, MemberOutcome{UserID: 31, DeliveryID: inApp[0].DeliveryID, Outcome: OutcomeEnqueued}, res.Members[0])
	assert.Equal(t, MemberOutcome{UserID: 32, DeliveryID: inApp[1].DeliveryID, Outcome: OutcomeEnqueued}, res.Members[1])
	require.Len(t, res.Recipients, 1)
	assert.Equal(t, 1, h.store.withTxN, "members are written in the same transaction as the event")
}

func TestPlan_InAppPayloadIsTitleAndBodyOnly(t *testing.T) {
	h := newHarness(t, nil)
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "pii-person@acme.test")}
	h.store.members = []int{31}

	_, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.NoError(t, err)

	inApp := inAppDeliveries(h)
	require.Len(t, inApp, 1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(inApp[0].Payload, &payload))
	assert.Equal(t, map[string]any{"title": "SUBJECT-TEXT", "body": "BODY-TEXT"}, payload)
	assert.NotContains(t, string(inApp[0].Payload), "pii-person@acme.test")
}

func TestPlan_InAppUsesTheRealTemplates(t *testing.T) {
	r, err := NewTemplateRenderer()
	require.NoError(t, err)
	h := newHarness(t, r)
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
	h.store.members = []int{31}

	_, err = h.planner.Plan(context.Background(), alarmTrigger)
	require.NoError(t, err)

	var msg InAppMessage
	require.NoError(t, json.Unmarshal(inAppDeliveries(h)[0].Payload, &msg))
	assert.Equal(t, "Forklift 7 triggered an alarm", msg.Title)
	assert.Contains(t, msg.Body, "UTC")
}

func TestPlan_MembersAreAlertedWhenEveryContactIsSkipped(t *testing.T) {
	h := newHarness(t, nil)
	inactive := emailSub(1, "gone@acme.test")
	inactive.RecipientActive = false
	noAddress := notificationrecipient.Subscriber{SubscriptionID: 2, RecipientID: 2, Channel: "sms", RecipientActive: true}
	h.store.subs = []notificationrecipient.Subscriber{inactive, noAddress}
	h.store.members = []int{31}

	res, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.NoError(t, err)
	assert.Equal(t, Outcome(""), res.Outcome)
	require.Len(t, h.store.deliveries, 1)
	assert.Equal(t, notificationdelivery.ChannelInApp, h.store.deliveries[0].Channel)
	require.Len(t, res.Members, 1)
	assert.Equal(t, OutcomeEnqueued, res.Members[0].Outcome)
}

func TestPlan_NoInAppAlertWithoutASubscriber(t *testing.T) {
	cases := map[string]func(h *harness){
		"no subscribers": func(*harness) {},
		"asset deleted": func(h *harness) {
			h.store.assets = map[int]storage.AssetIdentity{}
			h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
		},
		"unentitled": func(h *harness) {
			h.store.entitled = false
			h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
		},
		"event already planned": func(h *harness) {
			h.store.eventInserted = false
			h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.store.members = []int{31}
			setup(h)

			res, err := h.planner.Plan(context.Background(), alarmTrigger)
			require.NoError(t, err)
			assert.Zero(t, h.store.membersN, "members are not looked up")
			assert.Empty(t, inAppDeliveries(h))
			assert.Empty(t, res.Members)
		})
	}
}

func TestPlan_NoMembersLeavesTheContactPlanAlone(t *testing.T) {
	h := newHarness(t, nil)
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}

	res, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.NoError(t, err)
	assert.Equal(t, 1, h.store.membersN)
	require.Len(t, h.store.deliveries, 1)
	assert.Equal(t, notificationdelivery.ChannelEmail, h.store.deliveries[0].Channel)
	assert.Empty(t, res.Members)
}

func TestPlan_MemberLookupErrorFailsThePlan(t *testing.T) {
	h := newHarness(t, nil)
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
	h.store.membersErr = errors.New("db down")

	_, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrInvalidTrigger), "worth retrying: the retry reads the members again")
	assert.Equal(t, float64(1), counterValue(t, h.registry, "trakrf_notification_delivery_planning_outcomes_total",
		map[string]string{"source": "alarm", "outcome": "failed"}))
	assert.Zero(t, counterValue(t, h.registry, "trakrf_outbox_enqueues_total", map[string]string{"result": "ok"}))
}

// inAppOnlyFails renders every channel but in-app.
type inAppOnlyFails struct{ fakeRenderer }

func (r inAppOnlyFails) Render(source notificationevent.Source, ch notificationdelivery.Channel, d TemplateData) (Rendered, error) {
	if ch == notificationdelivery.ChannelInApp {
		return Rendered{}, errors.New("bad in-app template")
	}
	return r.fakeRenderer.Render(source, ch, d)
}

func TestPlan_InAppRenderErrorWritesNothing(t *testing.T) {
	h := newHarness(t, inAppOnlyFails{})
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
	h.store.members = []int{31}

	_, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.Error(t, err)
	assert.Zero(t, h.store.withTxN)
}

func TestPlan_MembersCountAsOutboxEnqueuesNotPlanningOutcomes(t *testing.T) {
	h := newHarness(t, nil)
	h.store.subs = []notificationrecipient.Subscriber{emailSub(1, "a@acme.test")}
	h.store.members = []int{31, 32}

	_, err := h.planner.Plan(context.Background(), alarmTrigger)
	require.NoError(t, err)
	assert.Equal(t, float64(3), counterValue(t, h.registry, "trakrf_outbox_enqueues_total", map[string]string{"result": "ok"}))
	assert.Equal(t, float64(1), counterValue(t, h.registry, "trakrf_notification_delivery_planning_outcomes_total",
		map[string]string{"source": "alarm", "outcome": "enqueued"}))
	assert.Contains(t, h.logs.String(), `"in_app_enqueued":2`)
	assert.Contains(t, h.logs.String(), `"user_id":31`)
	assert.NotContains(t, h.logs.String(), "SUBJECT-TEXT")
}
