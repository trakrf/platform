package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
)

const notificationDeliveryColumns = `id, public_id, org_id, delivery_id, channel, river_job_id, state,
	attempt_count, last_error_kind, provider_message_id, created_at, last_attempted_at, finalized_at,
	event_id, recipient_id, asset_id, payload, outcome, outcome_at,
	user_id, viewed_at`

// scanNotificationDelivery scans notificationDeliveryColumns, in order.
func scanNotificationDelivery(row pgx.Row, d *notificationdelivery.NotificationDelivery) error {
	var channel, state string
	err := row.Scan(
		&d.ID, &d.PublicID, &d.OrgID, &d.DeliveryID, &channel, &d.RiverJobID, &state,
		&d.AttemptCount, &d.LastErrorKind, &d.ProviderMessageID,
		&d.CreatedAt, &d.LastAttemptedAt, &d.FinalizedAt,
		&d.EventID, &d.RecipientID, &d.AssetID, &d.Payload, &d.Outcome, &d.OutcomeAt,
		&d.UserID, &d.ViewedAt)
	if err != nil {
		return err
	}
	d.Channel = notificationdelivery.Channel(channel)
	d.State = notificationdelivery.State(state)
	return nil
}

// InsertNotificationDeliveryTx inserts an audit row inside the caller's
// transaction (TRA-1192). Call this in the same tx as the River job insert
// (see outbox.Enqueue) so a caller rollback removes both together. It writes
// no routing context, so it refuses in-app deliveries, which need a member.
func (s *Storage) InsertNotificationDeliveryTx(ctx context.Context, tx pgx.Tx, orgID int, d notificationdelivery.NotificationDelivery) (int64, error) {
	if d.Channel == notificationdelivery.ChannelInApp {
		return 0, errors.New("in-app deliveries need routing context: use InsertNotificationDeliveryIfAbsentTx")
	}
	const query = `INSERT INTO trakrf.notification_deliveries
		(org_id, delivery_id, channel, state)
		VALUES ($1, $2, $3, $4)
		RETURNING id`

	var id int64
	err := tx.QueryRow(ctx, query, orgID, d.DeliveryID, string(d.Channel), string(d.State)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("failed to insert notification delivery: %w", err)
	}
	return id, nil
}

// InsertNotificationDeliveryIfAbsentTx inserts an audit row with its routing
// context inside the caller's transaction, unless a row with the same
// (org_id, delivery_id) already exists. inserted=false means the delivery was
// enqueued earlier: the caller must not insert another job for it.
func (s *Storage) InsertNotificationDeliveryIfAbsentTx(ctx context.Context, tx pgx.Tx, orgID int, d notificationdelivery.NotificationDelivery) (int64, bool, error) {
	const query = `INSERT INTO trakrf.notification_deliveries
		(org_id, delivery_id, channel, state, event_id, recipient_id, asset_id, payload, user_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (org_id, delivery_id) DO NOTHING
		RETURNING id`

	var payload []byte
	if len(d.Payload) > 0 {
		payload = d.Payload
	}

	var id int64
	err := tx.QueryRow(ctx, query, orgID, d.DeliveryID, string(d.Channel), string(d.State),
		d.EventID, d.RecipientID, d.AssetID, payload, d.UserID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("failed to insert notification delivery: %w", err)
	}
	return id, true, nil
}

// SetNotificationDeliveryRiverJobIDTx records the River job ID against the
// audit row created in the same transaction, so the worker can look the
// audit row back up by job ID at work time.
func (s *Storage) SetNotificationDeliveryRiverJobIDTx(ctx context.Context, tx pgx.Tx, orgID int, id, riverJobID int64) error {
	const query = `UPDATE trakrf.notification_deliveries SET river_job_id = $1 WHERE id = $2 AND org_id = $3`
	_, err := tx.Exec(ctx, query, riverJobID, id, orgID)
	if err != nil {
		return fmt.Errorf("failed to link river job to notification delivery: %w", err)
	}
	return nil
}

// InsertNotificationDeliveriesIfAbsentTx is InsertNotificationDeliveryIfAbsentTx
// for many rows in one statement, so a caller holding locks holds them
// briefly. ids follows ds: ids[i] is the new row's id, or 0 when ds[i] was
// already in the outbox, including earlier in ds (the first one is inserted).
// All rows belong to orgID.
func (s *Storage) InsertNotificationDeliveriesIfAbsentTx(ctx context.Context, tx pgx.Tx, orgID int, ds []notificationdelivery.NotificationDelivery) ([]int64, error) {
	ids := make([]int64, len(ds))
	first := make(map[string]int, len(ds)) // delivery_id -> index sent
	var deliveryIDs, channels, states []string
	var eventIDs, recipientIDs, assetIDs, userIDs []*int64
	var payloads []*string
	for i, d := range ds {
		if _, seen := first[d.DeliveryID]; seen {
			continue
		}
		first[d.DeliveryID] = i
		deliveryIDs = append(deliveryIDs, d.DeliveryID)
		channels = append(channels, string(d.Channel))
		states = append(states, string(d.State))
		eventIDs = append(eventIDs, optionalID(d.EventID))
		recipientIDs = append(recipientIDs, optionalID(d.RecipientID))
		assetIDs = append(assetIDs, optionalID(d.AssetID))
		userIDs = append(userIDs, optionalID(d.UserID))
		var payload *string
		if len(d.Payload) > 0 {
			p := string(d.Payload)
			payload = &p
		}
		payloads = append(payloads, payload)
	}
	if len(deliveryIDs) == 0 {
		return ids, nil
	}

	const query = `INSERT INTO trakrf.notification_deliveries
		(org_id, delivery_id, channel, state, event_id, recipient_id, asset_id, payload, user_id)
		SELECT $1, u.delivery_id, u.channel, u.state, u.event_id, u.recipient_id, u.asset_id, u.payload::jsonb, u.user_id
		FROM unnest($2::text[], $3::text[], $4::text[], $5::bigint[], $6::bigint[], $7::bigint[], $8::text[], $9::bigint[])
			WITH ORDINALITY AS u(delivery_id, channel, state, event_id, recipient_id, asset_id, payload, user_id, ord)
		ORDER BY u.ord
		ON CONFLICT (org_id, delivery_id) DO NOTHING
		RETURNING id, delivery_id`

	rows, err := tx.Query(ctx, query, orgID, deliveryIDs, channels, states,
		eventIDs, recipientIDs, assetIDs, payloads, userIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to insert notification deliveries: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var deliveryID string
		if err := rows.Scan(&id, &deliveryID); err != nil {
			return nil, fmt.Errorf("failed to scan inserted notification delivery: %w", err)
		}
		ids[first[deliveryID]] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to insert notification deliveries: %w", err)
	}
	return ids, nil
}

// SetNotificationDeliveryRiverJobIDsTx is SetNotificationDeliveryRiverJobIDTx
// for many rows in one statement: ids[i] gets riverJobIDs[i].
func (s *Storage) SetNotificationDeliveryRiverJobIDsTx(ctx context.Context, tx pgx.Tx, orgID int, ids, riverJobIDs []int64) error {
	if len(ids) != len(riverJobIDs) {
		return fmt.Errorf("failed to link river jobs: %d deliveries but %d jobs", len(ids), len(riverJobIDs))
	}
	if len(ids) == 0 {
		return nil
	}
	const query = `UPDATE trakrf.notification_deliveries d
		SET river_job_id = u.river_job_id
		FROM unnest($2::bigint[], $3::bigint[]) AS u(id, river_job_id)
		WHERE d.id = u.id AND d.org_id = $1`
	if _, err := tx.Exec(ctx, query, orgID, ids, riverJobIDs); err != nil {
		return fmt.Errorf("failed to link river jobs to notification deliveries: %w", err)
	}
	return nil
}

// optionalID widens a nullable id for a bigint[] parameter.
func optionalID(id *int) *int64 {
	if id == nil {
		return nil
	}
	v := int64(*id)
	return &v
}

// GetNotificationDeliveryByDeliveryID resolves one audit row by its
// event x recipient x channel identity, scoped to orgID by RLS.
func (s *Storage) GetNotificationDeliveryByDeliveryID(ctx context.Context, orgID int, deliveryID string) (*notificationdelivery.NotificationDelivery, error) {
	const query = `SELECT ` + notificationDeliveryColumns + `
		FROM trakrf.notification_deliveries
		WHERE org_id = $1 AND delivery_id = $2`

	var d notificationdelivery.NotificationDelivery
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return scanNotificationDelivery(tx.QueryRow(ctx, query, orgID, deliveryID), &d)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("notification delivery %q not found", deliveryID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get notification delivery: %w", err)
	}
	return &d, nil
}

// GetNotificationDeliveryByRiverJobID resolves the audit row for a River job
// being worked.
func (s *Storage) GetNotificationDeliveryByRiverJobID(ctx context.Context, orgID int, riverJobID int64) (*notificationdelivery.NotificationDelivery, error) {
	const query = `SELECT ` + notificationDeliveryColumns + `
		FROM trakrf.notification_deliveries
		WHERE org_id = $1 AND river_job_id = $2`

	var d notificationdelivery.NotificationDelivery
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return scanNotificationDelivery(tx.QueryRow(ctx, query, orgID, riverJobID), &d)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("notification delivery for river job %d not found", riverJobID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get notification delivery by river job id: %w", err)
	}
	return &d, nil
}

// UpdateNotificationDeliveryState records one attempt outcome. State
// transitions to StateDelivered or StatePermanentlyFailed also set
// finalized_at; a transition to StateInFlight does not.
//
// A sent message is always recorded. A failed attempt does not overwrite a
// row that already finished, such as one an admin stopped while the attempt
// was out; that returns notificationdelivery.ErrFinished.
//
// An email's outcome is worked out after the attempt is committed, and a
// failure there is only logged. The provider already has the message: an error
// here would make the job send it again, and SMS has no idempotency key.
func (s *Storage) UpdateNotificationDeliveryState(ctx context.Context, orgID int, id int64, state notificationdelivery.State, errorKind, providerMessageID *string) error {
	finalize := state == notificationdelivery.StateDelivered || state == notificationdelivery.StatePermanentlyFailed

	query := `UPDATE trakrf.notification_deliveries
		SET state = $1, attempt_count = attempt_count + 1, last_error_kind = $2,
			provider_message_id = COALESCE($3, provider_message_id),
			last_attempted_at = $4`
	args := []interface{}{string(state), errorKind, providerMessageID, time.Now().UTC()}
	if finalize {
		query += `, finalized_at = $5 WHERE id = $6 AND org_id = $7`
		args = append(args, time.Now().UTC(), id, orgID)
	} else {
		query += ` WHERE id = $5 AND org_id = $6`
		args = append(args, id, orgID)
	}
	if state != notificationdelivery.StateDelivered {
		query += ` AND state NOT IN ('delivered', 'permanently_failed')`
	}
	query += ` RETURNING channel`

	var channel string
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, query, args...).Scan(&channel)
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if err := tx.QueryRow(ctx,
				`SELECT EXISTS (SELECT 1 FROM trakrf.notification_deliveries WHERE id = $1 AND org_id = $2)`,
				id, orgID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return notificationdelivery.ErrFinished
			}
			return fmt.Errorf("notification delivery %d not found for org %d", id, orgID)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to update notification delivery state: %w", err)
	}
	if providerMessageID != nil && channel == string(notificationdelivery.ChannelEmail) {
		s.applyEarlyEmailOutcome(ctx, orgID, id, *providerMessageID)
	}
	return nil
}

// applyEarlyEmailOutcome covers a provider callback that arrived before the
// message id was stored. Every later callback does this itself.
func (s *Storage) applyEarlyEmailOutcome(ctx context.Context, orgID int, id int64, messageID string) {
	// The worker's context has no deadline; never hold it up on a lock.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var deliveries []outcomeDelivery
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		deliveries, err = applyEmailOutcomeTx(ctx, tx, messageID)
		return err
	})
	if err == nil {
		err = s.blockEmailAddresses(ctx, deliveries)
	}
	if err == nil {
		return
	}
	// Log the code only: a database message can quote row contents.
	code := "unknown"
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code = pgErr.Code
	} else if errors.Is(err, context.DeadlineExceeded) {
		code = "timeout"
	}
	slog.Error("email outcome or address block not applied after send", "org_id", orgID, "delivery_row_id", id, "code", code)
}
