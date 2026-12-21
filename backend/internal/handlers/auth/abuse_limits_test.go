package auth

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/ratelimit"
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

func TestAbuseLimits_ResetEmailsCappedPerAddressWithoutSignal(t *testing.T) {
	svc := &stubAuthService{}
	h := newTestHandler(svc).WithAbuseLimits(AbuseLimits{ResetEmails: hourLimiter(t, 2)})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	body := func(addr string) string {
		return `{"email":"` + addr + `","reset_url":"https://app.trakrf.id/reset"}`
	}
	// Different source addresses: the cap follows the inbox, not the caller.
	for i, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		w := post(t, r, "/api/v1/auth/forgot-password", body("Victim@Example.com"), ip)
		require.Equalf(t, http.StatusOK, w.Code, "request %d answers 200 either way", i+1)
	}
	require.Len(t, svc.forgotCalls, 2, "the third email to the same inbox is not sent")

	w := post(t, r, "/api/v1/auth/forgot-password", body("VICTIM@example.COM"), "198.51.100.4")
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, svc.forgotCalls, 2, "letter case does not open a new bucket")

	post(t, r, "/api/v1/auth/forgot-password", body("other@example.com"), "198.51.100.1")
	require.Len(t, svc.forgotCalls, 3, "another address has its own cap")
}

func TestAbuseLimits_RoutesUseTheirOwnLimiters(t *testing.T) {
	h := newTestHandler(&stubAuthService{}).WithAbuseLimits(AbuseLimits{
		Signup:         hourLimiter(t, 1),
		Login:          hourLimiter(t, 1),
		ForgotPassword: hourLimiter(t, 1),
	})
	r := chi.NewRouter()
	h.RegisterRoutes(r, passthrough)

	for _, path := range []string{"/api/v1/auth/signup", "/api/v1/auth/login", "/api/v1/auth/forgot-password"} {
		first := post(t, r, path, "{}", "198.51.100.1")
		require.NotEqualf(t, http.StatusTooManyRequests, first.Code, "%s: first request is let through", path)
		require.Equal(t, http.StatusTooManyRequests, post(t, r, path, "{}", "198.51.100.1").Code, path)
		require.NotEqual(t, http.StatusTooManyRequests, post(t, r, path, "{}", "198.51.100.2").Code,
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
