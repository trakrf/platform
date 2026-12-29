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
// Users are locked first, the order RemoveMember takes them in. The second
// statement reads the memberships afresh: after waiting on a removal, the
// first one would still see the removed membership. It is limited to the
// users the first statement locked, so it never returns a user whose row is
// unlocked: writing that user's alert would wait on a RemoveMember that is
// waiting on this transaction's membership lock, and deadlock. A member who
// becomes active between the two statements is left out of this alert.
func (s *Storage) ListActiveMemberIDsTx(ctx context.Context, tx pgx.Tx, orgID int) ([]int, error) {
	lockRows, err := tx.Query(ctx,
		`SELECT u.id`+activeMemberFilter+` ORDER BY u.id FOR KEY SHARE OF u`, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to lock org members: %w", err)
	}
	locked, err := pgx.CollectRows(lockRows, pgx.RowTo[int])
	if err != nil {
		return nil, fmt.Errorf("failed to lock org members: %w", err)
	}
	if len(locked) == 0 {
		return []int{}, nil
	}
	rows, err := tx.Query(ctx,
		`SELECT ou.user_id`+activeMemberFilter+` AND ou.user_id = ANY($2)
		ORDER BY ou.user_id FOR SHARE OF ou`, orgID, locked)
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
