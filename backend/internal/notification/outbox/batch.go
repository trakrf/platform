package outbox

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
)

// BatchResult reports what happened to one command of a batch, in input
// order. A Duplicate was already in the outbox: it has no new row and no job.
type BatchResult struct {
	DeliveryID             string
	NotificationDeliveryID int64 // 0 when Duplicate
	RiverJobID             int64 // 0 when Duplicate
	Duplicate              bool
}

// JobInserter is the River surface the batch path needs. *river.Client[pgx.Tx]
// satisfies it; it is an interface so tests can fail the Nth insert.
type JobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

var _ JobInserter = (*river.Client[pgx.Tx])(nil)

// BatchJobInserter adds the one-statement insert EnqueueBatchTx uses.
type BatchJobInserter interface {
	JobInserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

var _ BatchJobInserter = (*river.Client[pgx.Tx])(nil)

// InAppQueue is the River queue in-app deliveries run on. One alert can add a
// job per org member, so they get their own workers and never delay an email
// or SMS, which stay on river.QueueDefault.
const InAppQueue = "in_app"

// deliveryInsertOpts places a delivery job on its channel's queue.
func deliveryInsertOpts(ch notificationdelivery.Channel) *river.InsertOpts {
	opts := &river.InsertOpts{MaxAttempts: deliveryMaxAttempts}
	if ch == notificationdelivery.ChannelInApp {
		opts.Queue = InAppQueue
	}
	return opts
}

// batchTxStore is the storage surface EnqueueBatchTx needs inside the
// caller's transaction. *storage.Storage satisfies it structurally.
type batchTxStore interface {
	InsertNotificationDeliveriesIfAbsentTx(ctx context.Context, tx pgx.Tx, orgID int, ds []notificationdelivery.NotificationDelivery) ([]int64, error)
	SetNotificationDeliveryRiverJobIDsTx(ctx context.Context, tx pgx.Tx, orgID int, ids, riverJobIDs []int64) error
}

// batchStore adds the transaction boundary BatchEnqueuer opens itself.
type batchStore interface {
	batchTxStore
	WithOrgTx(ctx context.Context, orgID int, fn func(tx pgx.Tx) error) error
}

// EnqueueBatchTx records each command as a pending delivery and inserts its
// River job, inside the caller's transaction. Every command must belong to
// one org. The rows, the jobs and the links between them are each written in
// one statement, so locks the caller holds are held briefly. It never
// commits or rolls back: any error means the caller must roll back, so the
// batch lands whole or not at all. A command whose DeliveryID is already in
// the outbox (including earlier in the same batch) is reported as Duplicate
// and gets no job. Records no metrics — the caller knows when the tx commits.
func EnqueueBatchTx(ctx context.Context, tx pgx.Tx, store batchTxStore, jobs BatchJobInserter, cmds []Command) ([]BatchResult, error) {
	if len(cmds) == 0 {
		return nil, nil
	}
	orgID := cmds[0].OrgID
	deliveries := make([]notificationdelivery.NotificationDelivery, len(cmds))
	for i, cmd := range cmds {
		if cmd.OrgID != orgID {
			return nil, fmt.Errorf("delivery %s belongs to org %d, not batch org %d", cmd.DeliveryID, cmd.OrgID, orgID)
		}
		deliveries[i] = toDelivery(cmd)
	}

	ids, err := store.InsertNotificationDeliveriesIfAbsentTx(ctx, tx, orgID, deliveries)
	if err != nil {
		return nil, err
	}
	if len(ids) != len(cmds) {
		return nil, fmt.Errorf("failed to enqueue batch: %d ids for %d deliveries", len(ids), len(cmds))
	}

	results := make([]BatchResult, len(cmds))
	var params []river.InsertManyParams
	var inserted []int // indexes of cmds that got a row
	for i, cmd := range cmds {
		results[i] = BatchResult{DeliveryID: cmd.DeliveryID, NotificationDeliveryID: ids[i], Duplicate: ids[i] == 0}
		if ids[i] == 0 {
			continue
		}
		inserted = append(inserted, i)
		params = append(params, river.InsertManyParams{
			Args:       DeliveryJobArgs{OrgID: orgID, NotificationDeliveryID: ids[i]},
			InsertOpts: deliveryInsertOpts(cmd.Channel),
		})
	}
	if len(params) == 0 {
		return results, nil
	}

	jobIDs, err := insertJobs(ctx, tx, jobs, params)
	if err != nil {
		// DeliveryIDs only: the payload carries PII and stays out of errors.
		return nil, fmt.Errorf("failed to enqueue deliveries %s..%s: %w",
			cmds[inserted[0]].DeliveryID, cmds[inserted[len(inserted)-1]].DeliveryID, err)
	}
	deliveryIDs := make([]int64, len(inserted))
	riverJobIDs := make([]int64, len(inserted))
	for n, i := range inserted {
		jobID, ok := jobIDs[ids[i]]
		if !ok {
			return nil, fmt.Errorf("failed to enqueue delivery %s: no river job returned", cmds[i].DeliveryID)
		}
		deliveryIDs[n], riverJobIDs[n] = ids[i], jobID
		results[i].RiverJobID = jobID
	}
	if err := store.SetNotificationDeliveryRiverJobIDsTx(ctx, tx, orgID, deliveryIDs, riverJobIDs); err != nil {
		return nil, err
	}
	return results, nil
}

// insertJobs inserts the delivery jobs in one call and maps each delivery
// row id to its job id. It goes by the job's args, not by position.
func insertJobs(ctx context.Context, tx pgx.Tx, jobs BatchJobInserter, params []river.InsertManyParams) (map[int64]int64, error) {
	res, err := jobs.InsertManyTx(ctx, tx, params)
	if err != nil {
		return nil, fmt.Errorf("failed to enqueue river jobs: %w", err)
	}
	byDelivery := make(map[int64]int64, len(res))
	for _, r := range res {
		var args DeliveryJobArgs
		if err := json.Unmarshal(r.Job.EncodedArgs, &args); err != nil {
			return nil, fmt.Errorf("failed to read river job %d args: %w", r.Job.ID, err)
		}
		byDelivery[args.NotificationDeliveryID] = r.Job.ID
	}
	return byDelivery, nil
}

// toDelivery maps a command onto a pending audit row; zero routing values
// become NULL.
func toDelivery(cmd Command) notificationdelivery.NotificationDelivery {
	d := notificationdelivery.NotificationDelivery{
		DeliveryID: cmd.DeliveryID,
		Channel:    cmd.Channel,
		State:      notificationdelivery.StatePending,
		Payload:    cmd.Payload,
	}
	if cmd.EventID != 0 {
		d.EventID = &cmd.EventID
	}
	if cmd.RecipientID != 0 {
		d.RecipientID = &cmd.RecipientID
	}
	if cmd.AssetID != 0 {
		d.AssetID = &cmd.AssetID
	}
	if cmd.UserID != 0 {
		d.UserID = &cmd.UserID
	}
	return d
}

// BatchEnqueuer enqueues a batch for one org in its own transaction and
// records metrics only once that transaction has committed.
type BatchEnqueuer struct {
	store   batchStore
	jobs    BatchJobInserter
	metrics *Metrics
}

func NewBatchEnqueuer(store batchStore, jobs BatchJobInserter, metrics *Metrics) *BatchEnqueuer {
	return &BatchEnqueuer{store: store, jobs: jobs, metrics: metrics}
}

// EnqueueBatch enqueues cmds atomically for orgID. An empty batch opens no
// transaction. Every command must belong to orgID; a mismatch is refused
// before any transaction opens. On error nothing is committed and nothing
// is counted.
func (e *BatchEnqueuer) EnqueueBatch(ctx context.Context, orgID int, cmds []Command) ([]BatchResult, error) {
	if len(cmds) == 0 {
		return nil, nil
	}
	for _, cmd := range cmds {
		if cmd.OrgID != orgID {
			return nil, fmt.Errorf("delivery %s belongs to org %d, not batch org %d", cmd.DeliveryID, cmd.OrgID, orgID)
		}
	}

	var results []BatchResult
	err := e.store.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		results, err = EnqueueBatchTx(ctx, tx, e.store, e.jobs, cmds)
		return err
	})
	if err != nil {
		return nil, err
	}

	for _, result := range results {
		if result.Duplicate {
			e.metrics.RecordEnqueue(EnqueueDuplicate)
		} else {
			e.metrics.RecordEnqueue(EnqueueOK)
		}
	}
	return results, nil
}
