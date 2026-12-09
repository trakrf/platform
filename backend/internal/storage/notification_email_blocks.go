package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrRecipientEmailBounced: email to the contact's address hard-bounced, so
	// nothing more is sent to it. A corrected address is not blocked.
	ErrRecipientEmailBounced = errors.New("email to this address bounced")
	// ErrRecipientEmailComplained: the address marked an alert as spam. An
	// operator cannot undo that.
	ErrRecipientEmailComplained = errors.New("this address marked an alert email as spam")
)

// checkEmailNotBlocked refuses an address that has an uncleared bounce or spam
// complaint block in the org. A complaint is reported first: it is the one an
// operator can never lift. Other opt-outs are checked elsewhere.
func checkEmailNotBlocked(ctx context.Context, tx pgx.Tx, orgID int, address string) error {
	var reason string
	err := tx.QueryRow(ctx, `
		SELECT reason FROM trakrf.notification_suppressions
		 WHERE org_id = $1 AND channel = 'email' AND lower(address) = lower($2)
		   AND reason IN ('email_bounce', 'email_complaint') AND cleared_at IS NULL
		 ORDER BY reason = 'email_complaint' DESC
		 LIMIT 1`, orgID, address).Scan(&reason)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	case reason == "email_complaint":
		return ErrRecipientEmailComplained
	default:
		return ErrRecipientEmailBounced
	}
}

func isEmailBlockedSentinel(err error) bool {
	return errors.Is(err, ErrRecipientEmailBounced) || errors.Is(err, ErrRecipientEmailComplained)
}
