package outbox

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river/rivertype"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
)

// JobCanceler cancels a River job inside the caller's transaction.
// *river.Client[pgx.Tx] satisfies it.
type JobCanceler interface {
	JobCancelTx(ctx context.Context, tx pgx.Tx, jobID int64) (*rivertype.JobRow, error)
}

// waitingStore is the storage surface WaitingDeliveries needs. Satisfied
// structurally by *storage.Storage.
type waitingStore interface {
	WithOrgTx(ctx context.Context, orgID int, fn func(tx pgx.Tx) error) error
	ListWaitingNotificationDeliveries(ctx context.Context) ([]notificationdelivery.OrgWaiting, error)
	StopWaitingNotificationDeliveriesTx(ctx context.Context, tx pgx.Tx, orgID int) (int, []int64, error)
}

// WaitingDeliveries lets a TrakRF superadmin see and stop deliveries that are
// waiting because a provider refused our account. A stopped delivery is kept
// as permanently_failed with last_error_kind canceled_by_admin, and its job is
// cancelled so it is not sent even if the account works again a moment later.
type WaitingDeliveries struct {
	store waitingStore
	jobs  JobCanceler
}

func NewWaitingDeliveries(store waitingStore, jobs JobCanceler) *WaitingDeliveries {
	return &WaitingDeliveries{store: store, jobs: jobs}
}

// List counts waiting deliveries per org.
func (w *WaitingDeliveries) List(ctx context.Context) ([]notificationdelivery.OrgWaiting, error) {
	return w.store.ListWaitingNotificationDeliveries(ctx)
}

// StopOrg stops orgID's waiting deliveries and returns how many it stopped.
// The rows and their jobs change in one transaction.
func (w *WaitingDeliveries) StopOrg(ctx context.Context, orgID int) (int, error) {
	var stopped int
	err := w.store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		n, jobIDs, err := w.store.StopWaitingNotificationDeliveriesTx(ctx, tx, orgID)
		if err != nil {
			return err
		}
		for _, id := range jobIDs {
			if _, err := w.jobs.JobCancelTx(ctx, tx, id); err != nil {
				return fmt.Errorf("failed to cancel waiting delivery job: %w", err)
			}
		}
		stopped = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return stopped, nil
}

// StopAll stops every org's waiting deliveries, one org per transaction, and
// returns how many it stopped. On error, orgs already done stay stopped.
func (w *WaitingDeliveries) StopAll(ctx context.Context) (int, error) {
	orgs, err := w.List(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, org := range orgs {
		n, err := w.StopOrg(ctx, org.OrgID)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}
