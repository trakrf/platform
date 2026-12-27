package middleware

import (
	"context"
	"net/http"
	"time"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// SessionStore reports whether a session token issued at issuedAt has been
// overtaken by a password change or the user's deletion.
type SessionStore interface {
	IsSessionStale(ctx context.Context, userID int, issuedAt time.Time) (bool, error)
}

// RequireFreshSession refuses a session token issued before the user's last
// password change, or whose user has been deleted. Such a token otherwise works
// until it expires, so this goes on routes that grant access which outlasts it (a
// new credential, member or email address), delete an org, member or user, or
// stop alerts. An API-key caller passes; a password change does not affect it.
func RequireFreshSession(store SessionStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if claims := GetUserClaims(r); claims != nil {
				reqID := GetRequestID(r.Context())
				stale, err := store.IsSessionStale(r.Context(), claims.UserID, claims.IssuedAtTime())
				if err != nil {
					logger.Get().Error().Err(err).Int("user_id", claims.UserID).Str("request_id", reqID).
						Msg("Failed to check session")
					httputil.WriteJSONError(w, r, http.StatusInternalServerError, errors.ErrInternal,
						"Failed to check session", reqID)
					return
				}
				if stale {
					httputil.Respond401(w, r, Detail401InvalidOrExpiredToken, reqID)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
