package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/middleware"
	authmodels "github.com/trakrf/platform/backend/internal/models/auth"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	authservice "github.com/trakrf/platform/backend/internal/services/auth"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

func hourLimiter(t *testing.T, n int) *ratelimit.Limiter {
	t.Helper()
	lim := ratelimit.NewLimiter(ratelimit.Config{Quota: n, Window: time.Hour, Burst: n})
	t.Cleanup(lim.Close)
	return lim
}

func passthrough(next http.Handler) http.Handler { return next }

func post(t *testing.T, r http.Handler, path, body, ip string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":5000"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

const signupBody = `{"email":"a@example.com","password":"Sup3r-secret-pw","org_name":"Acme","name":"A","phone":"+15555550100","website":"https://acme.example"}`

func resetBody(addr string) string {
	return `{"email":"` + addr + `","reset_url":"https://app.trakrf.id/reset"}`
}

func TestAbuseLimits_OneCallerCannotBlockAnothersReset(t *testing.T) {
	svc := &stubAuthService{}
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{
		ResetEmailsPerCaller:  hourLimiter(t, 3),
		ResetEmailsPerAddress: hourLimiter(t, 10),
	})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	// An attacker spends its own allowance for the victim's address...
	for i := 0; i < 5; i++ {
		w := post(t, r, "/api/v1/auth/forgot-password", resetBody("victim@example.com"), "198.51.100.66")
		require.Equal(t, http.StatusOK, w.Code, "answers 200 either way")
	}
	require.Len(t, svc.forgotCalls, 3, "the attacker gets 3 emails, then none")

	// ...and the victim, from their own address, still gets one.
	w := post(t, r, "/api/v1/auth/forgot-password", resetBody("Victim@Example.com"), "203.0.113.5")
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, svc.forgotCalls, 4, "the owner's reset is sent")
}

func TestAbuseLimits_AddressCeilingStopsFloodingFromManyIPs(t *testing.T) {
	svc := &stubAuthService{}
	perCaller := hourLimiter(t, 3)
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{
		ResetEmailsPerCaller:  perCaller,
		ResetEmailsPerAddress: hourLimiter(t, 2),
	})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	for i, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		require.Equalf(t, http.StatusOK, post(t, r, "/api/v1/auth/forgot-password", resetBody("victim@example.com"), ip).Code, "request %d", i+1)
	}
	require.Len(t, svc.forgotCalls, 2, "the address-wide ceiling holds across IPs")

	// The refused caller was not charged, so it keeps its full allowance.
	d := perCaller.Allow("victim@example.com|198.51.100.3")
	require.Equal(t, 2, d.Remaining, "3 minus this probe; the refused request was refunded")

	post(t, r, "/api/v1/auth/forgot-password", resetBody("other@example.com"), "198.51.100.1")
	require.Len(t, svc.forgotCalls, 3, "another address has its own ceiling")
}

func TestAbuseLimits_FailedSignupsAreNotCharged(t *testing.T) {
	svc := &stubAuthService{signupErr: errors.New("email already exists")}
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{Signup: hourLimiter(t, 1)})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	for i := 0; i < 3; i++ {
		w := post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.1")
		require.NotEqualf(t, http.StatusTooManyRequests, w.Code, "failed signup %d is refunded (got %d: %s)", i+1, w.Code, w.Body.String())
	}
}

func TestAbuseLimits_RoutesUseTheirOwnLimiters(t *testing.T) {
	h := newTestHandler(&stubAuthService{signupResult: &authmodels.AuthResponse{}}).WithAbuseLimits(AbuseLimits{
		Signup:         hourLimiter(t, 1),
		Login:          hourLimiter(t, 1),
		ForgotPassword: hourLimiter(t, 1),
	})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	// Signup is charged only when an account is made, so it needs a body
	// that succeeds; login and forgot-password charge every attempt.
	bodies := map[string]string{
		"/api/v1/auth/signup":          signupBody,
		"/api/v1/auth/login":           "{}",
		"/api/v1/auth/forgot-password": "{}",
	}
	for path, body := range bodies {
		first := post(t, r, path, body, "198.51.100.1")
		require.NotEqualf(t, http.StatusTooManyRequests, first.Code, "%s: first request is let through", path)
		require.Equal(t, http.StatusTooManyRequests, post(t, r, path, body, "198.51.100.1").Code, path)
		require.NotEqual(t, http.StatusTooManyRequests, post(t, r, path, body, "198.51.100.2").Code,
			"%s: another address is not affected", path)
	}

	// Unlimited routes stay unlimited.
	for i := 0; i < 5; i++ {
		require.NotEqual(t, http.StatusTooManyRequests, post(t, r, "/api/v1/auth/reset-password", "{}", "198.51.100.1").Code)
	}
}

func TestAbuseLimits_ZeroValueLimitsNothing(t *testing.T) {
	svc := &stubAuthService{}
	r := chi.NewRouter()
	newTestHandler(svc).RegisterRoutes(r, passthrough)
	for i := 0; i < 30; i++ {
		require.NotEqual(t, http.StatusTooManyRequests, post(t, r, "/api/v1/auth/login", "{}", "198.51.100.1").Code)
		post(t, r, "/api/v1/auth/forgot-password", `{"email":"a@example.com","reset_url":"https://x.example/r"}`, "198.51.100.1")
	}
	require.Len(t, svc.forgotCalls, 30)
}

func TestAbuseLimits_InvitedSignupsAreNotCharged(t *testing.T) {
	svc := &stubAuthService{signupResult: &authmodels.AuthResponse{}}
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{Signup: hourLimiter(t, 1)})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	invited := `{"email":"new@example.com","password":"Sup3r-secret-pw","invitation_token":"tok"}`
	for i := 0; i < 12; i++ {
		w := post(t, r, "/api/v1/auth/signup", invited, "198.51.100.1")
		require.Equalf(t, http.StatusCreated, w.Code, "invited signup %d from one office: %s", i+1, w.Body.String())
	}

	require.Equal(t, http.StatusCreated, post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.1").Code,
		"invited signups left the self-service quota untouched")
	require.Equal(t, http.StatusTooManyRequests, post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.1").Code)

	// A made-up token is not a way around the limit: it skips the charge,
	// but the service rejects it and no account is made.
	svc.signupResult, svc.signupErr = nil, errors.New("invalid_token")
	w := post(t, r, "/api/v1/auth/signup", invited, "198.51.100.1")
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAbuseLimits_EverySignupAttemptIsCharged(t *testing.T) {
	svc := &stubAuthService{signupErr: errors.New("email already exists")}
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{
		Signup:         hourLimiter(t, 10),
		SignupAttempts: hourLimiter(t, 3),
	})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	invited := `{"email":"new@example.com","password":"Sup3r-secret-pw","invitation_token":"made-up"}`
	require.Equal(t, http.StatusConflict, post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.1").Code)
	require.Equal(t, http.StatusConflict, post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.1").Code)
	require.NotEqual(t, http.StatusTooManyRequests, post(t, r, "/api/v1/auth/signup", invited, "198.51.100.1").Code)

	w := post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.1")
	require.Equal(t, http.StatusTooManyRequests, w.Code, "failed and invited attempts all count toward the attempt limit")
	w = post(t, r, "/api/v1/auth/signup", invited, "198.51.100.1")
	require.Equal(t, http.StatusTooManyRequests, w.Code, "a made-up token does not get around it")
	require.NotEqual(t, http.StatusTooManyRequests, post(t, r, "/api/v1/auth/signup", signupBody, "198.51.100.2").Code)
}

func TestAbuseLimits_ChangePassword(t *testing.T) {
	svc := &stubAuthService{changePasswordErr: authservice.ErrInvalidCurrentPassword}
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{
		ChangePasswordPerCaller: hourLimiter(t, 2),
		ChangePasswordPerUser:   hourLimiter(t, 3),
	})

	change := func(userID int, ip string) int {
		r := chi.NewRouter()
		h.RegisterRoutes(r, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx := context.WithValue(req.Context(), middleware.UserClaimsKey, &jwt.Claims{UserID: userID})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/auth/password",
			strings.NewReader(`{"current_password":"a-guess-1","new_password":"newpass123"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = ip + ":1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	const thief, owner = "198.51.100.1", "198.51.100.2"
	require.Equal(t, http.StatusBadRequest, change(1, thief))
	require.Equal(t, http.StatusBadRequest, change(1, thief))
	for range 5 {
		require.Equal(t, http.StatusTooManyRequests, change(1, thief))
	}
	require.Equal(t, http.StatusBadRequest, change(1, owner), "one caller cannot use up the user's allowance")
	require.Equal(t, http.StatusTooManyRequests, change(1, owner), "the ceiling covers all callers together")
	require.Equal(t, http.StatusBadRequest, change(2, thief), "another user has their own allowance")
}
