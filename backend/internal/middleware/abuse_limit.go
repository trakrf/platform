package middleware

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	"github.com/trakrf/platform/backend/internal/util/clientip"
)

// LimitKey picks the bucket a request is charged to. An empty key lets the
// request through uncharged.
type LimitKey func(r *http.Request) string

// ByClientIP charges the caller's address, as clientip resolves it.
func ByClientIP(r *http.Request) string {
	return clientip.FromRequest(r)
}

// BySessionUser charges the session user. Requests without user claims pass
// through: the auth middleware in front of the route rejects those.
func BySessionUser(r *http.Request) string {
	c := GetUserClaims(r)
	if c == nil {
		return ""
	}
	return strconv.Itoa(c.UserID)
}

// AbuseLimit meters a route that a person, not an integration, calls: signup,
// login, password reset, org creation. Unlike RateLimit it does not depend on
// an API key; key decides which bucket is charged. name labels the limit in
// logs. The response carries that bucket's X-RateLimit-* values, and a denial
// is the same 429 envelope RateLimit writes.
//
// A nil lim disables the limit, which is how non-production environments run
// e2e suites that sign up and log in far more often than any person.
func AbuseLimit(lim *ratelimit.Limiter, name string, key LimitKey) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if lim == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			k := key(r)
			if k == "" {
				next.ServeHTTP(w, r)
				return
			}
			d := lim.Allow(k)
			writeRateLimitHeaders(w, d)
			if !d.Allowed {
				logger.Get().Warn().
					Str("request_id", GetRequestID(r.Context())).
					Str("limit", name).
					Str("key", k).
					Str("path", r.URL.Path).
					Msg("abuse limit exceeded")
				retrySec := retryAfterSeconds(d)
				writeRateLimitedDetail(w, r, retrySec, "Too many attempts. Try again in "+humanWait(retrySec)+".")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// humanWait renders a wait for the person reading the error, rounded up so it
// is never shorter than Retry-After.
func humanWait(sec int) string {
	switch {
	case sec < 60:
		return plural(sec, "second")
	case sec < 3600:
		return plural((sec+59)/60, "minute")
	default:
		return plural((sec+3599)/3600, "hour")
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
