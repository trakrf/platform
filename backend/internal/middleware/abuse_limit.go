package middleware

import (
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	"github.com/trakrf/platform/backend/internal/util/clientip"
)

// LimitKey picks the bucket a request is charged to. An empty key lets the
// request through uncharged.
type LimitKey func(r *http.Request) string

// ByClientIP charges the caller's address, as clientip resolves it. An IPv6
// caller is charged per /64: one home line or server usually holds a whole
// /64, so a per-address key would hand it a fresh bucket on every request.
func ByClientIP(r *http.Request) string {
	ip := clientip.FromRequest(r)
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() {
		return ip
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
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

// AbuseLimit meters a route that a person, not an integration, calls: login,
// password reset. Unlike RateLimit it does not depend on an API key; key
// decides which bucket is charged. name labels the limit in logs. Every
// attempt is charged. The response carries that bucket's X-RateLimit-*
// values, and a denial is the same rate_limited 429 RateLimit writes.
//
// A nil lim disables the limit, which is how non-production environments run
// e2e suites that sign up and log in far more often than any person.
func AbuseLimit(lim *ratelimit.Limiter, name string, key LimitKey) func(http.Handler) http.Handler {
	return abuseLimit(lim, name, key, false)
}

// AbuseLimitOnSuccess is AbuseLimit for a quota of things made, such as
// accounts or orgs: the request is refused once the quota is spent, but an
// attempt that does not answer 2xx (a taken name, a validation error, a 500)
// gets its token back.
func AbuseLimitOnSuccess(lim *ratelimit.Limiter, name string, key LimitKey) func(http.Handler) http.Handler {
	return abuseLimit(lim, name, key, true)
}

func abuseLimit(lim *ratelimit.Limiter, name string, key LimitKey, refundFailures bool) func(http.Handler) http.Handler {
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
			refund, ok := ChargeAbuseLimit(w, r, lim, name, k)
			if !ok {
				return
			}
			if !refundFailures {
				next.ServeHTTP(w, r)
				return
			}
			rec := &statusRecorder{ResponseWriter: w}
			succeeded := false
			defer func() {
				if !succeeded {
					refund()
				}
			}()
			next.ServeHTTP(rec, r)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			succeeded = status >= 200 && status < 300
		})
	}
}

// ChargeAbuseLimit charges key one token from lim and writes the bucket's
// X-RateLimit-* headers. When the bucket is empty it writes the 429 and
// returns false. refund gives the token back. For a handler that can only
// tell after decoding the body whether a request should be charged; routes
// that always charge use AbuseLimit or AbuseLimitOnSuccess instead.
func ChargeAbuseLimit(w http.ResponseWriter, r *http.Request, lim *ratelimit.Limiter, name, key string) (refund func(), ok bool) {
	d, refund := lim.Charge(key)
	writeRateLimitHeaders(w, d)
	if d.Allowed {
		return refund, true
	}
	logger.Get().Warn().
		Str("request_id", GetRequestID(r.Context())).
		Str("limit", name).
		Str("key", key).
		Str("path", r.URL.Path).
		Msg("abuse limit exceeded")
	retrySec := retryAfterSeconds(d)
	writeRateLimitedDetail(w, r, retrySec, "Too many attempts. Try again in "+humanWait(retrySec)+".")
	return refund, false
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
