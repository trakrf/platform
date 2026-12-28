package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// activeMemberFilter selects the org's members who get in-app alerts: an
// active membership that is not deleted, of a user who is not deleted.
const activeMemberFilter = `
	FROM trakrf.org_users ou
	JOIN trakrf.users u ON u.id = ou.user_id
	WHERE ou.org_id = $1 AND ou.status = 'active'
	  AND ou.deleted_at IS NULL AND u.deleted_at IS NULL`

// ListActiveMemberIDsTx returns the ids of orgID's active members, in id
// order, for in-app alerts. It holds them until tx ends, so none can be
// removed before the alert rows naming them are written.
//
// Users are locked first, the order RemoveMember takes them in, so the two
// never deadlock. The second statement reads the memberships afresh: after
// waiting on a removal, the first one would still see the removed membership.
func (s *Storage) ListActiveMemberIDsTx(ctx context.Context, tx pgx.Tx, orgID int) ([]int, error) {
	if _, err := tx.Exec(ctx,
		`SELECT u.id`+activeMemberFilter+` ORDER BY u.id FOR KEY SHARE OF u`, orgID); err != nil {
		return nil, fmt.Errorf("failed to lock org members: %w", err)
	}
	rows, err := tx.Query(ctx,
		`SELECT ou.user_id`+activeMemberFilter+` ORDER BY ou.user_id FOR SHARE OF ou`, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to list org members: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return nil, fmt.Errorf("failed to list org members: %w", err)
	}
	if ids == nil {
		ids = []int{}
	}
	return ids, nil
}
