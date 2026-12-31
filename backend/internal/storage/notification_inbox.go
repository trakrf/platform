package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/trakrf/platform/backend/internal/models/notificationevent"
	"github.com/trakrf/platform/backend/internal/models/notificationinbox"
)

// inboxWhere selects one member's alerts in one org: their delivered in-app
// rows. $1 is the org, $2 the member. Row level security limits every query
// to the org as well; the explicit org_id also lets the partial inbox indexes
// serve it. In-app rows always carry their event and asset; requiring them
// keeps the count equal to the rows the page can join.
const inboxWhere = ` WHERE d.org_id = $1 AND d.user_id = $2
	AND d.channel = 'in_app' AND d.state = 'delivered'
	AND d.finalized_at IS NOT NULL AND d.event_id IS NOT NULL AND d.asset_id IS NOT NULL`

const inboxFrom = ` FROM trakrf.notification_deliveries d`

// ListNotificationInbox returns a page of the member's in-app alerts in the
// org, newest first, with the total and the number unread, both before
// paging. Paging is by offset, so an alert arriving between two page reads
// shifts the later page. The asset's name is its current one; a deleted
// asset is soft-deleted and still resolves.
func (s *Storage) ListNotificationInbox(ctx context.Context, orgID, userID, limit, offset int) ([]notificationinbox.Item, int, int, error) {
	countQuery := `SELECT count(*), count(*) FILTER (WHERE d.viewed_at IS NULL)` + inboxFrom + inboxWhere
	listQuery := `WITH page AS (SELECT d.id` + inboxFrom + inboxWhere + `
			ORDER BY d.finalized_at DESC, d.id DESC LIMIT $3 OFFSET $4)
		SELECT d.public_id, d.asset_id, a.name, e.source,
			COALESCE(d.payload->>'title', ''), COALESCE(d.payload->>'body', ''),
			d.finalized_at, d.viewed_at
		FROM page
		JOIN trakrf.notification_deliveries d ON d.id = page.id
		JOIN trakrf.notification_events e ON e.org_id = d.org_id AND e.id = d.event_id
		JOIN trakrf.assets a ON a.id = d.asset_id
		ORDER BY d.finalized_at DESC, d.id DESC`

	items := []notificationinbox.Item{}
	var total, unread int
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, countQuery, orgID, userID).Scan(&total, &unread); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, listQuery, orgID, userID, limit, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				it     notificationinbox.Item
				source string
			)
			if err := rows.Scan(&it.ID, &it.AssetID, &it.AssetName, &source,
				&it.Title, &it.Body, &it.SentAt, &it.ViewedAt); err != nil {
				return err
			}
			it.Type = notificationevent.Source(source)
			it.SentAt = it.SentAt.UTC()
			if it.ViewedAt != nil {
				v := it.ViewedAt.UTC()
				it.ViewedAt = &v
			}
			items = append(items, it)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, 0, 0, fmt.Errorf("failed to list notification inbox: %w", err)
	}
	return items, total, unread, nil
}

// MarkNotificationInboxItemViewed records that the member opened the alert
// with this public id. It reports whether the alert was unread until now; an
// alert already viewed keeps its first view time. An id that is not one of
// the member's delivered alerts in the org is notificationinbox.ErrItemNotFound.
func (s *Storage) MarkNotificationInboxItemViewed(ctx context.Context, orgID, userID int, publicID int64) (bool, error) {
	var changed bool
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE trakrf.notification_deliveries d SET viewed_at = now()`+
			inboxWhere+` AND d.public_id = $3 AND d.viewed_at IS NULL`, orgID, userID, publicID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			changed = true
			return nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1`+inboxFrom+inboxWhere+` AND d.public_id = $3)`,
			orgID, userID, publicID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return notificationinbox.ErrItemNotFound
		}
		return nil
	})
	if errors.Is(err, notificationinbox.ErrItemNotFound) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("failed to mark notification viewed: %w", err)
	}
	return changed, nil
}

// MarkAllNotificationInboxViewed records that the member opened every unread
// alert of theirs in the org, and returns how many that was. An alert
// delivered after this runs stays unread.
func (s *Storage) MarkAllNotificationInboxViewed(ctx context.Context, orgID, userID int) (int64, error) {
	var n int64
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE trakrf.notification_deliveries d SET viewed_at = now()`+
			inboxWhere+` AND d.viewed_at IS NULL`, orgID, userID)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("failed to mark all notifications viewed: %w", err)
	}
	return n, nil
}
