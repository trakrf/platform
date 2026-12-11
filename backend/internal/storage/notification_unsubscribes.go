package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// EmailUnsubscribe is what a person has chosen to stop.
type EmailUnsubscribe struct {
	Asset bool // alerts about the one asset
	Org   bool // every alert email from the org
}

// SetEmailUnsubscribed turns a person's own opt-out on or off, for one asset or,
// with a nil assetID, for the whole org. Repeating a call changes nothing.
// Turning it off never lifts a bounce, complaint or manual block. The address
// is PII and stays out of the error text.
func (s *Storage) SetEmailUnsubscribed(ctx context.Context, orgID int, address string, assetID *int, off bool) error {
	query := `
		UPDATE trakrf.notification_suppressions SET cleared_at = now()
		WHERE org_id = $1 AND channel = 'email' AND lower(address) = lower($2)
		  AND reason = 'email_unsubscribe' AND asset_id IS NOT DISTINCT FROM $3::bigint
		  AND cleared_at IS NULL`
	if off {
		query = `
			INSERT INTO trakrf.notification_suppressions (org_id, channel, address, reason, asset_id)
			VALUES ($1, 'email', $2, 'email_unsubscribe', $3::bigint)
			ON CONFLICT (org_id, channel, lower(address), reason, asset_id) WHERE cleared_at IS NULL
			DO NOTHING`
	}
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, query, orgID, address, assetID)
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to set email unsubscribe: %w", err)
	}
	return nil
}

// GetEmailUnsubscribe reports the person's own opt-outs that cover assetID.
func (s *Storage) GetEmailUnsubscribe(ctx context.Context, orgID int, address string, assetID int) (EmailUnsubscribe, error) {
	const query = `
		SELECT COALESCE(bool_or(asset_id = $3), false), COALESCE(bool_or(asset_id IS NULL), false)
		FROM trakrf.notification_suppressions
		WHERE org_id = $1 AND channel = 'email' AND lower(address) = lower($2)
		  AND reason = 'email_unsubscribe' AND cleared_at IS NULL`
	var got EmailUnsubscribe
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, orgID, address, assetID).Scan(&got.Asset, &got.Org)
	})
	if err != nil {
		return EmailUnsubscribe{}, fmt.Errorf("failed to read email unsubscribe: %w", err)
	}
	return got, nil
}

// AlertEmail says who one alert email went to and what it was about.
type AlertEmail struct {
	Address   string // PII: never log it
	AssetID   int
	AssetName string
	OrgName   string
}

// GetAlertEmail finds an alert email by its delivery's public id. The address is
// the one it was sent to, even if the contact has changed since. It returns nil
// when the org has no such email.
func (s *Storage) GetAlertEmail(ctx context.Context, orgID int, publicID int64) (*AlertEmail, error) {
	const query = `
		SELECT d.payload->>'to', a.id, a.name, o.name
		FROM trakrf.notification_deliveries d
		JOIN trakrf.assets a ON a.id = d.asset_id
		JOIN trakrf.organizations o ON o.id = d.org_id
		WHERE d.org_id = $1 AND d.public_id = $2 AND d.channel = 'email' AND d.payload->>'to' <> ''`
	var got AlertEmail
	err := s.WithOrgTx(ctx, orgID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, orgID, publicID).Scan(&got.Address, &got.AssetID, &got.AssetName, &got.OrgName)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to find alert email: %w", err)
	}
	return &got, nil
}
