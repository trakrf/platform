package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
)

var (
	ErrNotificationRecipientNotFound = errors.New("notification recipient not found")
	ErrSubscriptionAssetNotFound     = errors.New("asset not found")
	ErrChannelContactMismatch        = errors.New("channel requires a matching contact on the recipient")
	// ErrRecipientUnsubscribed: the contact's email address unsubscribed itself
	// from the asset or the whole org. An operator can never undo that.
	ErrRecipientUnsubscribed = errors.New("recipient unsubscribed from these alerts")
)

const notificationRecipientColumns = `id, org_id, name, email, phone, is_active, created_at, updated_at, deleted_at`

func scanNotificationRecipient(row pgx.Row, r *notificationrecipient.Recipient) error {
	return row.Scan(&r.ID, &r.OrgID, &r.Name, &r.Email, &r.Phone, &r.IsActive, &r.CreatedAt, &r.UpdatedAt, &r.DeletedAt)
}

// selectRecipientWithCount reads recipients aliased r with their count of
// non-deleted assets that have at least one active subscription.
const selectRecipientWithCount = `SELECT ` + notificationRecipientColumns + `,
		(SELECT count(DISTINCT sub.asset_id)
		   FROM trakrf.asset_notification_recipients sub
		   JOIN trakrf.assets a ON a.id = sub.asset_id AND a.deleted_at IS NULL
		  WHERE sub.org_id = r.org_id AND sub.recipient_id = r.id AND sub.is_active),
		(SELECT CASE WHEN bool_or(ns.reason = 'email_complaint') THEN 'complained' ELSE 'bounced' END
		   FROM trakrf.notification_suppressions ns
		  WHERE ns.org_id = r.org_id AND ns.channel = 'email' AND lower(ns.address) = lower(r.email)
		    AND ns.reason IN ('email_bounce', 'email_complaint') AND ns.cleared_at IS NULL
		 HAVING count(*) > 0)
		FROM trakrf.notification_recipients r`

func scanRecipientWithCount(row pgx.Row, r *notificationrecipient.RecipientWithCount) error {
	return row.Scan(&r.ID, &r.OrgID, &r.Name, &r.Email, &r.Phone, &r.IsActive, &r.CreatedAt, &r.UpdatedAt, &r.DeletedAt, &r.SubscribedAssetCount, &r.EmailBlocked)
}

func (s *Storage) CreateNotificationRecipient(ctx context.Context, orgID int, req notificationrecipient.CreateRecipientRequest) (*notificationrecipient.Recipient, error) {
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	query := `
		INSERT INTO trakrf.notification_recipients (org_id, name, email, phone, is_active)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING ` + notificationRecipientColumns

	var r notificationrecipient.Recipient
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return scanNotificationRecipient(tx.QueryRow(ctx, query, orgID, req.Name, req.Email, req.Phone, isActive), &r)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create notification recipient: %w", err)
	}
	return &r, nil
}

func (s *Storage) ListNotificationRecipients(ctx context.Context, orgID int) ([]notificationrecipient.RecipientWithCount, error) {
	query := selectRecipientWithCount + `
		WHERE r.org_id = $1 AND r.deleted_at IS NULL
		ORDER BY r.created_at DESC`
	out := []notificationrecipient.RecipientWithCount{}
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r notificationrecipient.RecipientWithCount
			if err := scanRecipientWithCount(rows, &r); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list notification recipients: %w", err)
	}
	return out, nil
}

// GetNotificationRecipient returns the live recipient or (nil, nil) if not found.
func (s *Storage) GetNotificationRecipient(ctx context.Context, orgID, id int) (*notificationrecipient.RecipientWithCount, error) {
	query := selectRecipientWithCount + `
		WHERE r.id = $1 AND r.org_id = $2 AND r.deleted_at IS NULL`
	var r notificationrecipient.RecipientWithCount
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return scanRecipientWithCount(tx.QueryRow(ctx, query, id, orgID), &r)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get notification recipient: %w", err)
	}
	return &r, nil
}

// UpdateNotificationRecipient applies only the fields that are set. Contacts
// cannot be cleared here, so the contact-present check always holds.
func (s *Storage) UpdateNotificationRecipient(ctx context.Context, orgID, id int, req notificationrecipient.UpdateRecipientRequest) (*notificationrecipient.Recipient, error) {
	query := `
		UPDATE trakrf.notification_recipients
		   SET name      = COALESCE($3, name),
		       email     = COALESCE($4, email),
		       phone     = COALESCE($5, phone),
		       is_active = COALESCE($6, is_active)
		 WHERE id = $1 AND org_id = $2 AND deleted_at IS NULL
		RETURNING ` + notificationRecipientColumns

	var r notificationrecipient.Recipient
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return scanNotificationRecipient(tx.QueryRow(ctx, query, id, orgID, req.Name, req.Email, req.Phone, req.IsActive), &r)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to update notification recipient: %w", err)
	}
	return &r, nil
}

// DeleteNotificationRecipient soft-deletes the recipient and switches its
// subscriptions off in the same transaction, so none stays live for a deleted
// contact and their history is kept.
func (s *Storage) DeleteNotificationRecipient(ctx context.Context, orgID, id int) (bool, error) {
	var rowsAffected int64
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `
			UPDATE trakrf.notification_recipients
			   SET deleted_at = NOW()
			 WHERE id = $1 AND org_id = $2 AND deleted_at IS NULL`, id, orgID)
		if err != nil {
			return err
		}
		rowsAffected = result.RowsAffected()
		if rowsAffected == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `
			UPDATE trakrf.asset_notification_recipients
			   SET is_active = false
			 WHERE recipient_id = $1 AND org_id = $2 AND is_active`, id, orgID)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("failed to delete notification recipient: %w", err)
	}
	return rowsAffected > 0, nil
}

// subscriptionColumns is read from trakrf.asset_notification_recipients,
// unaliased, in SELECT and RETURNING alike. The unsubscribed column looks up
// the contact's current address, so an opt-out follows the address, not the
// contact: changing the address away and back, or deleting and re-creating
// the contact, does not lose it.
const subscriptionColumns = `id, org_id, asset_id, recipient_id, channel, is_active,
	(asset_notification_recipients.channel = 'email' AND EXISTS (
		SELECT 1
		  FROM trakrf.notification_recipients nr
		  JOIN trakrf.notification_suppressions ns
		    ON ns.org_id = nr.org_id AND ns.channel = 'email' AND lower(ns.address) = lower(nr.email)
		 WHERE nr.id = asset_notification_recipients.recipient_id
		   AND nr.org_id = asset_notification_recipients.org_id
		   AND ns.reason = 'email_unsubscribe' AND ns.cleared_at IS NULL
		   AND (ns.asset_id IS NULL OR ns.asset_id = asset_notification_recipients.asset_id))),
	created_at, updated_at`

func scanSubscription(row pgx.Row, sub *notificationrecipient.Subscription) error {
	return row.Scan(&sub.ID, &sub.OrgID, &sub.AssetID, &sub.RecipientID, &sub.Channel, &sub.IsActive, &sub.Unsubscribed, &sub.CreatedAt, &sub.UpdatedAt)
}

// checkSubscriptionTarget is the rule every active subscription must meet: a
// live asset, a live recipient, and the contact detail its channel needs. The
// trigger in migration 000047 enforces the same rules as a backstop. It returns
// the recipient's email address, nil for other channels.
func checkSubscriptionTarget(ctx context.Context, tx pgx.Tx, orgID, assetID, recipientID int, channel string) (*string, error) {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM trakrf.assets WHERE id = $1 AND org_id = $2 AND deleted_at IS NULL)`, assetID, orgID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrSubscriptionAssetNotFound
	}

	var email, phone *string
	err := tx.QueryRow(ctx, `SELECT email, phone FROM trakrf.notification_recipients WHERE id = $1 AND org_id = $2 AND deleted_at IS NULL`, recipientID, orgID).Scan(&email, &phone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotificationRecipientNotFound
	}
	if err != nil {
		return nil, err
	}
	if (channel == notificationrecipient.ChannelEmail && email == nil) || (channel == notificationrecipient.ChannelSMS && phone == nil) {
		return nil, ErrChannelContactMismatch
	}
	if channel != notificationrecipient.ChannelEmail {
		return nil, nil
	}
	return email, nil
}

// checkEmailAllowed refuses to turn email alerts on for an address that
// unsubscribed itself from the asset or the org, bounced, or complained. Only
// that person can undo an unsubscribe. A nil email (another channel) is
// allowed.
func checkEmailAllowed(ctx context.Context, tx pgx.Tx, orgID, assetID int, email *string) error {
	if email == nil {
		return nil
	}
	var unsubscribed bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM trakrf.notification_suppressions
			 WHERE org_id = $1 AND channel = 'email' AND lower(address) = lower($2)
			   AND reason = 'email_unsubscribe' AND cleared_at IS NULL
			   AND (asset_id IS NULL OR asset_id = $3))`,
		orgID, *email, assetID).Scan(&unsubscribed); err != nil {
		return err
	}
	if unsubscribed {
		return ErrRecipientUnsubscribed
	}
	return checkEmailNotBlocked(ctx, tx, orgID, *email)
}

func isSubscriptionSentinel(err error) bool {
	return errors.Is(err, ErrSubscriptionAssetNotFound) || errors.Is(err, ErrNotificationRecipientNotFound) ||
		errors.Is(err, ErrChannelContactMismatch) || errors.Is(err, ErrRecipientUnsubscribed) ||
		isEmailBlockedSentinel(err)
}

// CreateAssetNotificationSubscription subscribes a recipient to an asset on a
// channel. It is idempotent: one that is already on is returned unchanged, even
// if its address has since unsubscribed, bounced or complained, because those
// leave it on. One that is off is switched back on. Both report created false.
// Opt-outs and blocks refuse only creating or switching back on.
func (s *Storage) CreateAssetNotificationSubscription(ctx context.Context, orgID, assetID, recipientID int, channel string) (*notificationrecipient.Subscription, bool, error) {
	var sub notificationrecipient.Subscription
	created := false
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		email, err := checkSubscriptionTarget(ctx, tx, orgID, assetID, recipientID, channel)
		if err != nil {
			return err
		}
		readExisting := func() error {
			return scanSubscription(tx.QueryRow(ctx, `
				SELECT `+subscriptionColumns+`
				  FROM trakrf.asset_notification_recipients
				 WHERE org_id = $1 AND asset_id = $2 AND recipient_id = $3 AND channel = $4`,
				orgID, assetID, recipientID, channel), &sub)
		}
		if err := readExisting(); err == nil && sub.IsActive {
			return nil
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := checkEmailAllowed(ctx, tx, orgID, assetID, email); err != nil {
			return err
		}

		// The WHERE leaves a row that a concurrent call just switched on
		// untouched; that case returns no row and is read again.
		err = tx.QueryRow(ctx, `
			INSERT INTO trakrf.asset_notification_recipients (org_id, asset_id, recipient_id, channel)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT ON CONSTRAINT asset_notification_recipients_unique
			DO UPDATE SET is_active = true WHERE NOT trakrf.asset_notification_recipients.is_active
			RETURNING `+subscriptionColumns+`, (xmax = 0)`,
			orgID, assetID, recipientID, channel).
			Scan(&sub.ID, &sub.OrgID, &sub.AssetID, &sub.RecipientID, &sub.Channel, &sub.IsActive, &sub.Unsubscribed, &sub.CreatedAt, &sub.UpdatedAt, &created)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return readExisting()
	})
	if err != nil {
		if isSubscriptionSentinel(err) {
			return nil, false, err
		}
		return nil, false, fmt.Errorf("failed to create asset notification subscription: %w", err)
	}
	return &sub, created, nil
}

// ListAssetNotificationSubscriptions returns every subscription on the asset,
// switched-off ones included; is_active tells them apart.
func (s *Storage) ListAssetNotificationSubscriptions(ctx context.Context, orgID, assetID int) ([]notificationrecipient.Subscription, error) {
	query := `SELECT ` + subscriptionColumns + `
		FROM trakrf.asset_notification_recipients
		WHERE org_id = $1 AND asset_id = $2
		ORDER BY created_at, id`
	out := []notificationrecipient.Subscription{}
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, orgID, assetID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sub notificationrecipient.Subscription
			if err := scanSubscription(rows, &sub); err != nil {
				return err
			}
			out = append(out, sub)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list asset notification subscriptions: %w", err)
	}
	return out, nil
}

// UpdateAssetNotificationSubscription changes the channel or switches the
// subscription on or off, and returns (nil, nil) if it does not exist. A result
// that is active must still meet checkSubscriptionTarget and checkEmailAllowed;
// switching off always succeeds. Subscriptions are never deleted.
func (s *Storage) UpdateAssetNotificationSubscription(ctx context.Context, orgID, assetID, id int, req notificationrecipient.UpdateSubscriptionRequest) (*notificationrecipient.Subscription, error) {
	var sub notificationrecipient.Subscription
	found := true
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		err := scanSubscription(tx.QueryRow(ctx, `
			SELECT `+subscriptionColumns+`
			  FROM trakrf.asset_notification_recipients
			 WHERE id = $1 AND org_id = $2 AND asset_id = $3
			   FOR UPDATE`, id, orgID, assetID), &sub)
		if errors.Is(err, pgx.ErrNoRows) {
			found = false
			return nil
		}
		if err != nil {
			return err
		}

		channel, isActive := sub.Channel, sub.IsActive
		if req.Channel != nil {
			channel = *req.Channel
		}
		if req.IsActive != nil {
			isActive = *req.IsActive
		}
		if channel == sub.Channel && isActive == sub.IsActive {
			return nil
		}
		if isActive {
			email, err := checkSubscriptionTarget(ctx, tx, orgID, assetID, sub.RecipientID, channel)
			if err != nil {
				return err
			}
			if err := checkEmailAllowed(ctx, tx, orgID, assetID, email); err != nil {
				return err
			}
		}

		return scanSubscription(tx.QueryRow(ctx, `
			UPDATE trakrf.asset_notification_recipients
			   SET channel = $2, is_active = $3
			 WHERE id = $1
			RETURNING `+subscriptionColumns, id, channel, isActive), &sub)
	})
	if err != nil {
		if isSubscriptionSentinel(err) {
			return nil, err
		}
		return nil, fmt.Errorf("failed to update asset notification subscription: %w", err)
	}
	if !found {
		return nil, nil
	}
	return &sub, nil
}

// ListSubscribersForAsset returns the asset's switched-on subscriptions joined
// with their recipients, one row per channel, or an empty slice if there are
// none. A paused or deleted recipient is still returned: routing reports why it
// was skipped instead of losing it silently.
func (s *Storage) ListSubscribersForAsset(ctx context.Context, orgID, assetID int) ([]notificationrecipient.Subscriber, error) {
	query := `
		SELECT s.id, s.recipient_id, s.channel, r.name, r.email, r.phone, r.is_active, r.deleted_at
		  FROM trakrf.asset_notification_recipients s
		  JOIN trakrf.notification_recipients r ON r.id = s.recipient_id AND r.org_id = s.org_id
		 WHERE s.org_id = $1 AND s.asset_id = $2 AND s.is_active
		 ORDER BY s.id`
	out := []notificationrecipient.Subscriber{}
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, orgID, assetID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sub notificationrecipient.Subscriber
			if err := rows.Scan(&sub.SubscriptionID, &sub.RecipientID, &sub.Channel, &sub.Name, &sub.Email, &sub.Phone, &sub.RecipientActive, &sub.RecipientDeletedAt); err != nil {
				return err
			}
			out = append(out, sub)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list asset subscribers: %w", err)
	}
	return out, nil
}
