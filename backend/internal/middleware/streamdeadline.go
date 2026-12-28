package middleware

import (
	"context"
	"net/http"
	"time"
)

// maxStreamLifetime bounds every stream, however long its token lives, so
// connect-time checks run again at least this often.
const maxStreamLifetime = time.Hour

// StreamContext is the request context, ending when the session token expires
// or maxStreamLifetime after connect, whichever is first. A long-lived stream
// is authorised once, at connect; ending it makes the client reconnect with a
// fresh token, and the route's connect-time checks (such as org membership)
// run again.
func StreamContext(r *http.Request) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(maxStreamLifetime)
	if claims := GetUserClaims(r); claims != nil && claims.ExpiresAt != nil && claims.ExpiresAt.Before(deadline) {
		deadline = claims.ExpiresAt.Time
	}
	return context.WithDeadline(r.Context(), deadline)
}
