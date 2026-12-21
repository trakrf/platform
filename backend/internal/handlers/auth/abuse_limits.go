package auth

import (
	"net/http"
	"strings"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/ratelimit"
)

// AbuseLimits caps the unauthenticated auth routes. Any nil field leaves its
// route unlimited.
type AbuseLimits struct {
	Signup         *ratelimit.Limiter // per client IP
	Login          *ratelimit.Limiter // per client IP
	ForgotPassword *ratelimit.Limiter // per client IP
	// ResetEmails caps reset emails per address, so nobody can flood one
	// inbox from many IPs. Over the cap the request still answers 200, as it
	// does for an unknown address, and no email is sent.
	ResetEmails *ratelimit.Limiter
}

// WithAbuseLimits turns on the limits for the routes RegisterRoutes mounts.
func (handler *Handler) WithAbuseLimits(l AbuseLimits) *Handler {
	handler.limits = l
	return handler
}

// resetEmailAllowed reports whether another reset email may go to addr.
func (handler *Handler) resetEmailAllowed(r *http.Request, addr string) bool {
	if handler.limits.ResetEmails == nil {
		return true
	}
	if handler.limits.ResetEmails.Allow(strings.ToLower(strings.TrimSpace(addr))).Allowed {
		return true
	}
	logger.Get().Warn().
		Str("request_id", middleware.GetRequestID(r.Context())).
		Str("limit", "reset-email").
		Msg("abuse limit exceeded; reset email not sent")
	return false
}
