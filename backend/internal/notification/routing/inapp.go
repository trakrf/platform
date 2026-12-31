package routing

import (
	"encoding/json"
	"fmt"

	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
)

// MemberOutcome is what happened to one org member's in-app alert.
// DeliveryID is the delivery that was enqueued or found already enqueued.
type MemberOutcome struct {
	UserID     int
	DeliveryID string
	Outcome    Outcome
}

// buildInApp renders the in-app alert. Every member gets the same text, so it
// is rendered once, before any write.
func (p *DeliveryPlanner) buildInApp(source notificationevent.Source, data TemplateData) (*InAppMessage, error) {
	r, err := p.renderer.Render(source, notificationdelivery.ChannelInApp, data)
	if err != nil {
		return nil, fmt.Errorf("routing: render in-app alert: %w", err)
	}
	return &InAppMessage{Title: r.Subject, Body: r.Body}, nil
}

// memberCommands makes one in-app delivery per member. Each names the event
// and the asset, like a contact's delivery, and the member instead of a
// contact. The id is keyed by the member: the in_app channel in it keeps a
// member's id apart from a contact's with the same number.
func memberCommands(orgID, eventID, assetID int, msg InAppMessage, userIDs []int) ([]outbox.Command, error) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("routing: encode in-app alert: %w", err)
	}
	cmds := make([]outbox.Command, 0, len(userIDs))
	for _, uid := range userIDs {
		cmds = append(cmds, outbox.Command{
			DeliveryID: deliveryID(eventID, uid, notificationdelivery.ChannelInApp),
			OrgID:      orgID, Channel: notificationdelivery.ChannelInApp,
			EventID: eventID, UserID: uid, AssetID: assetID, Payload: payload,
		})
	}
	return cmds, nil
}

// memberOutcomes pairs each member with the result of their command.
func memberOutcomes(userIDs []int, results []outbox.BatchResult) []MemberOutcome {
	out := make([]MemberOutcome, 0, len(userIDs))
	for i, uid := range userIDs {
		o := OutcomeEnqueued
		if results[i].Duplicate {
			o = OutcomeDuplicate
		}
		out = append(out, MemberOutcome{UserID: uid, DeliveryID: results[i].DeliveryID, Outcome: o})
	}
	return out
}

// finishMembers records the outbox metrics and logs for committed in-app
// deliveries and adds their counts to the plan's summary. Members are left
// out of the planning outcomes metric, which counts triggers and contacts.
func (p *DeliveryPlanner) finishMembers(log zerolog.Logger, counts *zerolog.Event, members []MemberOutcome) {
	tally := map[Outcome]int{}
	for _, m := range members {
		if m.Outcome == OutcomeDuplicate {
			p.outboxMetrics.RecordEnqueue(outbox.EnqueueDuplicate)
		} else {
			p.outboxMetrics.RecordEnqueue(outbox.EnqueueOK)
		}
		tally[m.Outcome]++
		log.Debug().Int("user_id", m.UserID).Str("channel", string(notificationdelivery.ChannelInApp)).
			Str("delivery_id", m.DeliveryID).Str("outcome", string(m.Outcome)).Msg("notification member planned")
	}
	for o, n := range tally {
		counts.Int("in_app_"+string(o), n)
	}
}
