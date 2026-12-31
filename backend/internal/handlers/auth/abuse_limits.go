package auth

import (
	"net/http"
	"strings"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models/auth"
	"github.com/trakrf/platform/backend/internal/ratelimit"
)

// AbuseLimits caps the auth routes that check or reset a password or make an
// account. Any nil field leaves its limit off.
type AbuseLimits struct {
	// Signup is per client IP, charged per self-service account made. A
	// signup with an invitation token is never charged: an org admin invited
	// that person into an existing org, and only a valid token makes an
	// account, so a made-up token buys nothing.
	Signup *ratelimit.Limiter
	// SignupAttempts is per client IP and charges every signup attempt,
	// invited or not, refunded never. It bounds what failures cost: each one
	// still runs a bcrypt hash, and a 409 for a taken email tells the caller
	// the address has an account.
	SignupAttempts *ratelimit.Limiter
	Login          *ratelimit.Limiter // per client IP, every attempt
	ForgotPassword *ratelimit.Limiter // per client IP, every attempt
	// Password changes check the current password, so every attempt is a guess.
	// ChangePasswordPerCaller is per session user and client IP, so someone with
	// a stolen session cannot use up the owner's allowance. ChangePasswordPerUser
	// is a higher ceiling on guessing from many IPs.
	ChangePasswordPerCaller *ratelimit.Limiter
	ChangePasswordPerUser   *ratelimit.Limiter
	// Reset emails are capped twice. ResetEmailsPerCaller is per address and
	// client IP, so one caller cannot use up an address's allowance and keep
	// its owner from getting a reset. ResetEmailsPerAddress is a higher
	// address-wide ceiling against flooding one inbox from many IPs. Over
	// either cap the request still answers 200, as it does for an unknown
	// address, and no email is sent.
	ResetEmailsPerCaller  *ratelimit.Limiter
	ResetEmailsPerAddress *ratelimit.Limiter
}

// WithAbuseLimits turns on the limits for the routes RegisterRoutes mounts.
func (handler *Handler) WithAbuseLimits(l AbuseLimits) *Handler {
	handler.limits = l
	return handler
}

// chargeSignup applies the signup limit to a decoded request. ok is false
// when the 429 has been written. The caller must call done with whether the
// account was made; a failed self-service signup gets its token back.
func (handler *Handler) chargeSignup(w http.ResponseWriter, r *http.Request, req auth.SignupRequest) (done func(created bool), ok bool) {
	invited := req.InvitationToken != nil && *req.InvitationToken != ""
	if handler.limits.Signup == nil || invited {
		return func(bool) {}, true
	}
	refund, ok := middleware.ChargeAbuseLimit(w, r, handler.limits.Signup, "signup", middleware.ByClientIP(r))
	return func(created bool) {
		if !created {
			refund()
		}
	}, ok
}

// resetEmailAllowed reports whether another reset email may go to addr for
// this caller, charging both reset-email caps when it may.
func (handler *Handler) resetEmailAllowed(r *http.Request, addr string) bool {
	addr = strings.ToLower(strings.TrimSpace(addr))
	refundCaller := func() {}
	if lim := handler.limits.ResetEmailsPerCaller; lim != nil {
		d, refund := lim.Charge(addr + "|" + middleware.ByClientIP(r))
		if !d.Allowed {
			return handler.resetEmailRefused(r, "reset-email-caller")
		}
		refundCaller = refund
	}
	if lim := handler.limits.ResetEmailsPerAddress; lim != nil {
		if !lim.Allow(addr).Allowed {
			// The email is not sent, so this caller keeps its allowance.
			refundCaller()
			return handler.resetEmailRefused(r, "reset-email-address")
		}
	}
	return true
}

func (handler *Handler) resetEmailRefused(r *http.Request, limit string) bool {
	logger.Get().Warn().
		Str("request_id", middleware.GetRequestID(r.Context())).
		Str("limit", limit).
		Msg("abuse limit exceeded; reset email not sent")
	return false
}
