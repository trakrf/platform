package serve

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/notification/dispatch"
	"github.com/trakrf/platform/backend/internal/notification/email"
	"github.com/trakrf/platform/backend/internal/notification/inapp"
	"github.com/trakrf/platform/backend/internal/notification/outbox"
	"github.com/trakrf/platform/backend/internal/notification/routing"
	"github.com/trakrf/platform/backend/internal/notification/sms"
	"github.com/trakrf/platform/backend/internal/notification/unsubscribe"
	"github.com/trakrf/platform/backend/internal/storage"
)

// notificationDeliveryDeps are the collaborators of the delivery stack. A nil
// Email or SMS sender disables that channel; the runtime itself is never nil.
// Unsubscribe is required when Email is set.
type notificationDeliveryDeps struct {
	Store       *storage.Storage
	Pool        *pgxpool.Pool
	Email       email.Sender
	SMS         sms.Sender
	Unsubscribe *unsubscribe.Links
	Routing     routing.Config
	Registry    prometheus.Registerer
	Log         zerolog.Logger
}

// newNotificationDelivery builds the inserter, routing metrics, one set of
// outbox metrics (shared by the planner and the runtime, since a second
// registration on the same registry fails), the planner, the channel adapters
// (dispatch for email and SMS, inapp for in-app) and the runtime with the
// trigger worker registered. It starts nothing. The
// returned inserter is the insert-only client, for queueing triggers from
// detection.
func newNotificationDelivery(d notificationDeliveryDeps) (*outbox.Runtime, outbox.JobInserter, error) {
	templates, err := routing.NewTemplateRenderer()
	if err != nil {
		return nil, nil, err
	}
	jobInserter, err := outbox.NewInserter(d.Pool)
	if err != nil {
		return nil, nil, err
	}
	planningMetrics, err := routing.NewMetrics(d.Registry)
	if err != nil {
		return nil, nil, err
	}
	outboxMetrics, err := outbox.NewMetrics(d.Registry)
	if err != nil {
		return nil, nil, err
	}
	planner, err := routing.NewDeliveryPlanner(routing.Deps{
		Store:         d.Store,
		Jobs:          jobInserter,
		Renderer:      templates,
		Metrics:       planningMetrics,
		OutboxMetrics: outboxMetrics,
		PhoneRegion:   d.Routing.PhoneRegion,
		Log:           d.Log,
	})
	if err != nil {
		return nil, nil, err
	}
	deps := dispatch.Deps{
		Email:        d.Email,
		SMS:          d.SMS,
		Suppressions: d.Store,
		Log:          d.Log,
	}
	// A nil *Links must stay a nil interface, or dispatch.New cannot see
	// that it is missing.
	if d.Unsubscribe != nil {
		deps.Unsubscribe = d.Unsubscribe
	}
	adapter, err := dispatch.New(deps)
	if err != nil {
		return nil, nil, err
	}
	adapters := outbox.ByChannel{
		notificationdelivery.ChannelEmail: adapter,
		notificationdelivery.ChannelSMS:   adapter,
		notificationdelivery.ChannelInApp: inapp.New(d.Log),
	}
	runtime, err := outbox.NewRuntime(d.Pool, adapters, d.Store, outboxMetrics, routing.RegisterTriggerWorker(planner))
	if err != nil {
		return nil, nil, err
	}
	return runtime, jobInserter, nil
}

// stopOnce returns a func that calls stop on its first call only and reports
// a failure to onErr. The normal shutdown and the deferred early-return path
// share it, so the runtime is stopped once and logged once.
func stopOnce(stop func(context.Context) error, onErr func(error)) func(context.Context) {
	var once sync.Once
	return func(ctx context.Context) {
		once.Do(func() {
			if err := stop(ctx); err != nil {
				onErr(err)
			}
		})
	}
}
