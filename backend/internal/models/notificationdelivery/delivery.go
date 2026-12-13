// Package notificationdelivery defines the durable audit record for one
// notification delivery attempt lineage (TRA-1192). It is intentionally
// separate from River's own job bookkeeping: this table is the 3-month
// operator/audit surface, and rows here are never touched by River's job
// cleanup.
package notificationdelivery

import "time"

type Channel string

const (
	ChannelEmail Channel = "email"
	ChannelSMS   Channel = "sms"
)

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
	// Payload is the rendered message as raw JSON; nil means NULL. It holds
	// the recipient's address and message text, so never log it.
	Payload []byte
	// Outcome is nil until a provider callback reports a problem with the email.
	Outcome   *Outcome
	OutcomeAt *time.Time
}
