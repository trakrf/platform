// Package notificationdelivery defines the durable audit record for one
// notification delivery attempt lineage (TRA-1192). It is intentionally
// separate from River's own job bookkeeping: this table is the 3-month
// operator/audit surface, and rows here are never touched by River's job
// cleanup.
package notificationdelivery

import (
	"errors"
	"time"
)

type Channel string

const (
	ChannelEmail Channel = "email"
	ChannelSMS   Channel = "sms"
	// ChannelInApp is an alert shown in the app to one org member.
	ChannelInApp Channel = "in_app"
)

// TargetsMember reports whether a delivery on this channel goes to an org
// member (UserID) rather than a contact (RecipientID).
func (c Channel) TargetsMember() bool { return c == ChannelInApp }

type State string

const (
	StatePending           State = "pending"
	StateInFlight          State = "in_flight"
	StateDelivered         State = "delivered"
	StatePermanentlyFailed State = "permanently_failed"
)

// Outcome is what the provider reported after accepting an email. State keeps
// meaning "accepted by the provider"; Outcome says it did not arrive, or, for
// complained, that it arrived and the recipient marked it as spam.
type Outcome string

const (
	OutcomeBounced    Outcome = "bounced"
	OutcomeComplained Outcome = "complained"
	OutcomeSuppressed Outcome = "suppressed"
	OutcomeFailed     Outcome = "failed"
)

const (
	// ErrorKindAccount marks a delivery waiting because a provider refused our
	// own account. Such a row stays in_flight until it is sent or gives up.
	ErrorKindAccount = "account"
	// ErrorKindCanceledByAdmin marks a waiting delivery a TrakRF superadmin
	// stopped. The row is kept as permanently_failed.
	ErrorKindCanceledByAdmin = "canceled_by_admin"
)

// ErrFinished means a failed attempt was not recorded because the row had
// already finished, for example because an admin stopped it meanwhile.
var ErrFinished = errors.New("notification delivery already finished")

// OrgWaiting is how many of an org's deliveries are waiting on our provider
// account, for the superadmin view.
type OrgWaiting struct {
	OrgID              int       `json:"org_id"`
	OrgName            string    `json:"org_name"`
	Count              int       `json:"count"`
	OldestWaitingSince time.Time `json:"oldest_waiting_since"`
}

// NotificationDelivery is a notification_deliveries row.
type NotificationDelivery struct {
	ID int64
	// PublicID is the row's non-sequential public identifier. ID is a
	// sequence shared by all orgs, so only PublicID may leave the system
	// (e.g. in an email's unsubscribe link).
	PublicID          int64
	OrgID             int
	DeliveryID        string
	Channel           Channel
	RiverJobID        *int64
	State             State
	AttemptCount      int
	LastErrorKind     *string
	ProviderMessageID *string
	CreatedAt         time.Time
	LastAttemptedAt   *time.Time
	FinalizedAt       *time.Time
	// Routing context; nil on rows written before it was recorded.
	EventID     *int
	RecipientID *int
	AssetID     *int
	// UserID is the org member an in-app delivery is for; nil for email and SMS.
	UserID *int
	// ViewedAt is when the member opened an in-app delivery; nil means unread.
	// Only in-app deliveries have it.
	ViewedAt *time.Time
	// Payload is the rendered message as raw JSON; nil means NULL. It holds
	// the recipient's address and message text, so never log it.
	Payload []byte
	// Outcome is nil until a provider callback reports a problem with the email.
	Outcome   *Outcome
	OutcomeAt *time.Time
}
