package serve

import (
	"time"

	authhandler "github.com/trakrf/platform/backend/internal/handlers/auth"
	"github.com/trakrf/platform/backend/internal/ratelimit"
)

// abuseLimits holds the limiters for routes a person calls rather than an
// integration. They are in-process, like the API-key limiter: correct at one
// backend replica, per-pod and porous beyond that until rate limiting is
// distributed. A restart starts every bucket full.
type abuseLimits struct {
	auth      authhandler.AbuseLimits
	orgCreate *ratelimit.Limiter
}

// newAbuseLimits builds the limits for appEnv. Environments that allow test
// affordances (local, CI, preview) get none: e2e suites sign up and log in
// from one address far more often than a person would. Production and any
// unrecognised environment get all of them.
func newAbuseLimits(appEnv string) abuseLimits {
	if testAffordancesAllowed(appEnv) {
		return abuseLimits{}
	}
	return abuseLimits{
		auth: authhandler.AbuseLimits{
			// Throwaway accounts from one address. Only accounts made count, so
			// failed signups do not use up an office's shared allowance.
			Signup: windowLimiter(10, 24*time.Hour, 10),
			// Every signup attempt, failed or invited included: each one runs
			// a bcrypt hash, and a 409 confirms an address has an account.
			// Same shape as login, so an office onboarding invited people fits.
			SignupAttempts: perMinuteLimiter(10, 20),
			// Password guessing from one address. Room for an office behind one
			// NAT signing in at the start of the day.
			Login:                   perMinuteLimiter(10, 20),
			ForgotPassword:          windowLimiter(5, time.Hour, 5),
			ChangePasswordPerCaller: windowLimiter(10, time.Hour, 10),
			ChangePasswordPerUser:   windowLimiter(50, time.Hour, 50),
			ResetEmailsPerCaller:    windowLimiter(3, time.Hour, 3),
			ResetEmailsPerAddress:   windowLimiter(10, time.Hour, 10),
		},
		// Orgs made per user; a taken name or bad request is not charged.
		orgCreate: windowLimiter(3, 24*time.Hour, 3),
	}
}

// windowLimiter allows burst at once and refills quota per window. A bucket
// idle for a whole window is full again, so dropping it then loses nothing.
func windowLimiter(quota int, window time.Duration, burst int) *ratelimit.Limiter {
	return ratelimit.NewLimiter(ratelimit.Config{
		Quota:         quota,
		Window:        window,
		Burst:         burst,
		IdleTTL:       window,
		SweepInterval: 10 * time.Minute,
	})
}

// perMinuteLimiter allows burst at once, then perMinute a minute.
func perMinuteLimiter(perMinute, burst int) *ratelimit.Limiter {
	return ratelimit.NewLimiter(ratelimit.Config{
		RatePerMinute: perMinute,
		Burst:         burst,
		IdleTTL:       time.Hour,
		SweepInterval: 10 * time.Minute,
	})
}
