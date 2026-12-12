package outbox

import "time"

const (
	// accountHoldLimit is how long a delivery waits for our provider account to
	// work again, counted from when it was created.
	accountHoldLimit = 7 * 24 * time.Hour
	// repeatSafeLimit applies instead once an earlier attempt may have been
	// accepted: Resend recognises a repeated idempotency key for only 24 hours.
	repeatSafeLimit = 24 * time.Hour
)

// accountHold decides how long to wait before trying a delivery again after the
// provider refused our account. ok is false when the next try would be too late.
//
// River takes a snoozed attempt back off job.Attempt, so attempt 1 means every
// earlier try was also refused and nothing can have been sent.
func accountHold(age time.Duration, attempt int) (wait time.Duration, ok bool) {
	limit := accountHoldLimit
	if attempt > 1 {
		limit = repeatSafeLimit
	}
	wait = 5 * time.Minute
	if age >= time.Hour {
		wait = 15 * time.Minute
	}
	return wait, age+wait <= limit
}
