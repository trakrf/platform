package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

func requestWithClaims(parent context.Context, c *jwt.Claims) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/stream", nil)
	if c != nil {
		parent = middleware.WithUserClaimsForTest(parent, c)
	}
	return r.WithContext(parent)
}

// claimsExpiringAt builds the NumericDate directly: NewNumericDate rounds to
// whole seconds, too coarse for a sub-second expiry.
func claimsExpiringAt(exp time.Time) *jwt.Claims {
	return &jwt.Claims{UserID: 7, RegisteredClaims: gojwt.RegisteredClaims{ExpiresAt: &gojwt.NumericDate{Time: exp}}}
}

func TestStreamContext_EndsWhenTheTokenExpires(t *testing.T) {
	r := requestWithClaims(context.Background(), claimsExpiringAt(time.Now().Add(50*time.Millisecond)))
	ctx, cancel := middleware.StreamContext(r)
	defer cancel()

	select {
	case <-ctx.Done():
		assert.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	case <-time.After(200 * time.Millisecond):
		t.Fatal("stream context outlived the token")
	}
}

func TestStreamContext_DeadlineIsAnEarlierTokenExpiry(t *testing.T) {
	exp := time.Now().Add(30 * time.Minute)
	c := claimsExpiringAt(exp)
	require.Equal(t, exp, c.ExpiresAt.Time)
	ctx, cancel := middleware.StreamContext(requestWithClaims(context.Background(), c))
	defer cancel()

	dl, ok := ctx.Deadline()
	require.True(t, ok)
	assert.True(t, dl.Equal(c.ExpiresAt.Time), "deadline %v, want %v", dl, c.ExpiresAt.Time)
}

func TestStreamContext_IsCappedAtAnHour(t *testing.T) {
	cases := map[string]*jwt.Claims{
		"no claims":               nil,
		"no expiry set":           {UserID: 7},
		"token expires in 7 days": claimsExpiringAt(time.Now().Add(7 * 24 * time.Hour)),
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			parent, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()
			before := time.Now()
			ctx, cancel := middleware.StreamContext(requestWithClaims(parent, c))
			defer cancel()
			after := time.Now()

			dl, ok := ctx.Deadline()
			require.True(t, ok, "every stream has a deadline")
			assert.False(t, dl.Before(before.Add(time.Hour)), "deadline %v earlier than an hour", dl)
			assert.False(t, dl.After(after.Add(time.Hour)), "deadline %v later than an hour", dl)
		})
	}
}

func TestStreamContext_EndsWithTheRequest(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	ctx, cancel := middleware.StreamContext(requestWithClaims(parent, claimsExpiringAt(time.Now().Add(time.Hour))))
	defer cancel()

	cancelParent()
	select {
	case <-ctx.Done():
		assert.ErrorIs(t, ctx.Err(), context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("did not end with the request")
	}
}
