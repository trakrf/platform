package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

func newAbuseLimiter(t *testing.T, quota int) *ratelimit.Limiter {
	t.Helper()
	lim := ratelimit.NewLimiter(ratelimit.Config{
		Quota:  quota,
		Window: 24 * time.Hour,
		Burst:  quota,
		Clock:  ratelimit.NewFakeClock(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)),
	})
	t.Cleanup(lim.Close)
	return lim
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
}

func signupFrom(cfIP string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup", nil)
	r.RemoteAddr = "10.8.0.12:40000"
	r.Header.Set("X-Forwarded-For", "162.158.1.1")
	r.Header.Set("CF-Connecting-IP", cfIP)
	return r
}

func TestAbuseLimit_ByClientIPDeniesAfterQuota(t *testing.T) {
	h := AbuseLimit(newAbuseLimiter(t, 2), "signup", ByClientIP)(okHandler())

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signupFrom("203.0.113.7"))
		require.Equal(t, http.StatusCreated, w.Code)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, signupFrom("203.0.113.7"))
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "43200", w.Header().Get("Retry-After"), "one of 2 per day refills in 12h")
	require.Equal(t, "2;w=86400", w.Header().Get("RateLimit-Policy"))
	require.Equal(t, "0", w.Header().Get("X-RateLimit-Remaining"))

	var body struct {
		Error struct {
			Type   string `json:"type"`
			Detail string `json:"detail"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, string(errors.ErrRateLimited), body.Error.Type)
	require.Equal(t, "Too many attempts. Try again in 12 hours.", body.Error.Detail)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, signupFrom("203.0.113.8"))
	require.Equal(t, http.StatusCreated, w.Code, "another client behind the same edge has its own bucket")
}

func TestAbuseLimit_SpoofedForwardedForDoesNotEscapeTheBucket(t *testing.T) {
	h := AbuseLimit(newAbuseLimiter(t, 1), "signup", ByClientIP)(okHandler())

	req := func(fake string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup", nil)
		r.RemoteAddr = "10.8.0.12:40000"
		r.Header.Set("X-Forwarded-For", fake+", 198.51.100.9")
		return r
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, req("1.1.1.1"))
	require.Equal(t, http.StatusCreated, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, req("2.2.2.2"))
	require.Equal(t, http.StatusTooManyRequests, w.Code, "a new left-most XFF value is the same caller")
}

func TestAbuseLimit_BySessionUser(t *testing.T) {
	h := AbuseLimit(newAbuseLimiter(t, 1), "org-create", BySessionUser)(okHandler())

	as := func(userID int) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/orgs", nil)
		return r.WithContext(context.WithValue(r.Context(), UserClaimsKey, &jwt.Claims{UserID: userID}))
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, as(7))
	require.Equal(t, http.StatusCreated, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, as(7))
	require.Equal(t, http.StatusTooManyRequests, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, as(8))
	require.Equal(t, http.StatusCreated, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orgs", nil))
	require.Equal(t, http.StatusCreated, w.Code, "no claims: left to the auth middleware")
}

func TestAbuseLimit_NilLimiterIsPassThrough(t *testing.T) {
	h := AbuseLimit(nil, "signup", ByClientIP)(okHandler())
	for i := 0; i < 50; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signupFrom("203.0.113.7"))
		require.Equal(t, http.StatusCreated, w.Code)
		require.Empty(t, w.Header().Get("X-RateLimit-Limit"))
	}
}

func TestHumanWait(t *testing.T) {
	require.Equal(t, "1 second", humanWait(1))
	require.Equal(t, "59 seconds", humanWait(59))
	require.Equal(t, "1 minute", humanWait(60))
	require.Equal(t, "2 minutes", humanWait(61))
	require.Equal(t, "60 minutes", humanWait(3599))
	require.Equal(t, "1 hour", humanWait(3600))
	require.Equal(t, "3 hours", humanWait(8640))
}

func TestAbuseLimitOnSuccess_FailedAttemptsAreRefunded(t *testing.T) {
	status := http.StatusConflict
	h := AbuseLimitOnSuccess(newAbuseLimiter(t, 1), "org-create", ByClientIP)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))

	for i := 0; i < 5; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signupFrom("203.0.113.7"))
		require.Equalf(t, http.StatusConflict, w.Code, "failed attempt %d is not charged", i+1)
	}

	status = http.StatusCreated
	w := httptest.NewRecorder()
	h.ServeHTTP(w, signupFrom("203.0.113.7"))
	require.Equal(t, http.StatusCreated, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, signupFrom("203.0.113.7"))
	require.Equal(t, http.StatusTooManyRequests, w.Code, "the success used the quota")
}

func TestAbuseLimitOnSuccess_PanicIsRefunded(t *testing.T) {
	lim := newAbuseLimiter(t, 1)
	boom := AbuseLimitOnSuccess(lim, "signup", ByClientIP)(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	require.Panics(t, func() { boom.ServeHTTP(httptest.NewRecorder(), signupFrom("203.0.113.7")) })

	ok := AbuseLimitOnSuccess(lim, "signup", ByClientIP)(okHandler())
	w := httptest.NewRecorder()
	ok.ServeHTTP(w, signupFrom("203.0.113.7"))
	require.Equal(t, http.StatusCreated, w.Code)
}

func TestAbuseLimit_FailedLoginsAreCharged(t *testing.T) {
	h := AbuseLimit(newAbuseLimiter(t, 1), "login", ByClientIP)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, signupFrom("203.0.113.7"))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, signupFrom("203.0.113.7"))
	require.Equal(t, http.StatusTooManyRequests, w.Code, "guessing passwords costs a token each time")
}

func TestByClientIP_IPv6IsKeyedPerSlash64(t *testing.T) {
	a := ByClientIP(signupFrom("2001:db8:1:2::1"))
	b := ByClientIP(signupFrom("2001:db8:1:2:ffff:ffff:ffff:ffff"))
	c := ByClientIP(signupFrom("2001:db8:1:3::1"))
	require.Equal(t, "2001:db8:1:2::/64", a)
	require.Equal(t, a, b, "addresses in one /64 share a bucket")
	require.NotEqual(t, a, c)
	require.Equal(t, "203.0.113.7", ByClientIP(signupFrom("203.0.113.7")), "IPv4 stays per address")
}
