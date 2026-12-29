// Package notificationinbox defines one org member's in-app alerts: the
// in-app notification deliveries addressed to them, with their read state.
package notificationinbox

import (
	"errors"
	"time"

	"github.com/trakrf/platform/backend/internal/models/notificationevent"
)

// ErrItemNotFound means the id names no delivered in-app alert for the
// caller in their current org. Another member's or another org's alert is
// reported the same way, so the response does not reveal that it exists.
var ErrItemNotFound = errors.New("notification inbox item not found")

// Item is one in-app alert. ID is the delivery's public id. Title and body
// are the message as rendered when it was sent; AssetName is the asset's
// current name. SentAt is when the alert was delivered. ViewedAt is nil
// until the member opens it.
type Item struct {
	ID        int64                    `json:"id"`
	AssetID   int                      `json:"asset_id"`
	AssetName string                   `json:"asset_name"`
	Type      notificationevent.Source `json:"type"`
	Title     string                   `json:"title"`
	Body      string                   `json:"body"`
	SentAt    time.Time                `json:"sent_at"`
	ViewedAt  *time.Time               `json:"viewed_at"`
}
