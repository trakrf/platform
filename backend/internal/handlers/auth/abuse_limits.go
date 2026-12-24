package auth

import (
	"net/http"
	"strings"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/ratelimit"
)

// AbuseLimits caps the unauthenticated auth routes. Any nil field leaves its
// limit off.
type AbuseLimits struct {
	Signup         *ratelimit.Limiter // per client IP, charged per account made
	Login          *ratelimit.Limiter // per client IP, every attempt
	ForgotPassword *ratelimit.Limiter // per client IP, every attempt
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
