package storage

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
)

// A delivery is waiting when a provider refused our own account and the
// outbox worker is holding it for another try.
const waitingDeliveryFilter = `d.org_id = $1 AND d.state = 'in_flight' AND d.last_error_kind = '` +
	notificationdelivery.ErrorKindAccount + `'`

// ListWaitingNotificationDeliveries counts the deliveries waiting on our
// provider account, per org, for the superadmin view. Orgs with none are left
// out. Caller authorization is enforced by RequireSuperadmin.
//
// notification_deliveries is RLS-scoped, so rather than bypass RLS this reads
// each org under its own org context, in one transaction and one round trip.
// Deleted orgs are included: their queued alerts can still go out.
func (s *Storage) ListWaitingNotificationDeliveries(ctx context.Context) ([]notificationdelivery.OrgWaiting, error) {
	type org struct {
		id   int
		name string
	}
	var orgs []org
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM trakrf.organizations ORDER BY name, id`)
	if err != nil {
		return nil, fmt.Errorf("failed to list orgs for waiting deliveries: %w", err)
	}
	for rows.Next() {
		var o org
		if err := rows.Scan(&o.id, &o.name); err != nil {
			rows.Close()
			return nil, fmt.Errorf("failed to scan org for waiting deliveries: %w", err)
		}
		orgs = append(orgs, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list orgs for waiting deliveries: %w", err)
	}

	waiting := []notificationdelivery.OrgWaiting{}
	if len(orgs) == 0 {
		return waiting, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	batch := &pgx.Batch{}
	for _, o := range orgs {
		batch.Queue(`SELECT set_config('app.current_org_id', $1, true)`, strconv.Itoa(o.id))
		batch.Queue(`SELECT count(*), min(d.created_at) FROM trakrf.notification_deliveries d
			WHERE `+waitingDeliveryFilter, o.id)
	}
	results := tx.SendBatch(ctx, batch)
	for _, o := range orgs {
		if _, err := results.Exec(); err != nil {
			results.Close()
			return nil, fmt.Errorf("failed to set org context: %w", err)
		}
		var count int
		var oldest *time.Time
		if err := results.QueryRow().Scan(&count, &oldest); err != nil {
			results.Close()
			return nil, fmt.Errorf("failed to count waiting deliveries: %w", err)
		}
		if count > 0 {
			waiting = append(waiting, notificationdelivery.OrgWaiting{
				OrgID: o.id, OrgName: o.name, Count: count, OldestWaitingSince: *oldest,
			})
		}
	}
	if err := results.Close(); err != nil {
		return nil, fmt.Errorf("failed to count waiting deliveries: %w", err)
	}
	return waiting, nil
}

// StopWaitingNotificationDeliveriesTx marks orgID's waiting deliveries
// permanently_failed with last_error_kind canceled_by_admin, inside the
// caller's org-scoped transaction. It returns how many it stopped and the
// River jobs the caller must cancel in the same transaction.
//
// The jobs are locked first, so River cannot start one of them until the
// transaction ends, by which time it is cancelled. A job River is already
// working is left alone: that attempt records its own outcome, so a message
// that goes out is never recorded as stopped. If it is refused again it stays
// waiting and can be stopped again.
func (s *Storage) StopWaitingNotificationDeliveriesTx(ctx context.Context, tx pgx.Tx, orgID int) (int, []int64, error) {
	rows, err := tx.Query(ctx, `SELECT j.id FROM trakrf.river_job j
		WHERE j.state <> 'running'
		  AND j.id IN (SELECT d.river_job_id FROM trakrf.notification_deliveries d WHERE `+waitingDeliveryFilter+`)
		ORDER BY j.id
		FOR UPDATE OF j`, orgID)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to lock waiting delivery jobs: %w", err)
	}
	jobIDs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return 0, nil, fmt.Errorf("failed to lock waiting delivery jobs: %w", err)
	}
	if jobIDs == nil {
		jobIDs = []int64{}
	}

	tag, err := tx.Exec(ctx, `UPDATE trakrf.notification_deliveries d
		SET state = 'permanently_failed', last_error_kind = $2, finalized_at = now()
		WHERE `+waitingDeliveryFilter+`
		  AND (d.river_job_id = ANY($3)
		       OR NOT EXISTS (SELECT 1 FROM trakrf.river_job j WHERE j.id = d.river_job_id))`,
		orgID, notificationdelivery.ErrorKindCanceledByAdmin, jobIDs)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to stop waiting deliveries: %w", err)
	}
	return int(tag.RowsAffected()), jobIDs, nil
}
