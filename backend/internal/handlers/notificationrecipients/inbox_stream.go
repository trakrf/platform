package notificationrecipients

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models"
	apierrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/notification/inbox"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// inboxHeartbeat keeps an idle inbox stream alive through proxies and well
// inside the server IdleTimeout.
const inboxHeartbeat = 20 * time.Second

// inboxWriteTimeout bounds each write to an inbox stream. A client that stops
// reading fills the socket and the write fails, ending the stream, instead of
// blocking past the token deadline.
const inboxWriteTimeout = 30 * time.Second

// orgMembers answers whether a user may act in an org: a current member, or
// a superadmin, as the RBAC middleware allows. The storage satisfies it.
type orgMembers interface {
	GetUserOrgRole(ctx context.Context, userID, orgID int) (models.OrgRole, error)
	IsUserSuperadmin(ctx context.Context, userID int) (bool, error)
}

// WithInboxStream enables the member's inbox stream over b, admitting only
// current members of the caller's org. Without it the route is not mounted.
func (h *Handler) WithInboxStream(b *inbox.Broker, members orgMembers) *Handler {
	h.inbox = b
	h.members = members
	h.writeTimeout = inboxWriteTimeout
	return h
}

// InboxStream holds an SSE connection open, forwarding the caller's in-app
// notification events in their current org. It sends no snapshot: the client
// refetches the inbox on every (re)connect. The stream ends when the session
// token expires, so the client reconnects with a fresh token; when the
// stream falls behind, so the client refetches; when the member opens too
// many streams and this is the oldest, with a final stream.evicted frame;
// and when the broker closes at shutdown.
func (h *Handler) InboxStream(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	claims := middleware.GetUserClaims(r)
	if claims == nil {
		httputil.Respond401(w, r, "authentication required", reqID)
		return
	}
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}

	// The session's current org is not proof of membership: a member removed
	// since the token was issued is refused here.
	allowed, err := h.mayStream(r.Context(), claims.UserID, orgID)
	if err != nil {
		logger.Get().Error().Err(err).
			Int("user_id", claims.UserID).Int("org_id", orgID).Str("request_id", reqID).
			Msg("inbox stream: membership check failed")
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, apierrors.ErrInternal,
			"Failed to check membership", reqID)
		return
	}
	if !allowed {
		httputil.WriteJSONError(w, r, http.StatusForbidden, apierrors.ErrForbidden,
			"You are not a member of this organization", reqID)
		return
	}

	// The outermost writer must support flushing (see the reads stream).
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ctx, cancel := middleware.StreamContext(r)
	defer cancel()

	// Subscribe before the headers go out, so an event published as soon as
	// the client sees the connection is not lost.
	sub, err := h.inbox.Subscribe(orgID, claims.UserID)
	if err != nil { // the broker is closed: the server is shutting down
		httputil.WriteJSONError(w, r, http.StatusServiceUnavailable, apierrors.ErrInternal,
			"server is shutting down", reqID)
		return
	}
	defer sub.Cancel()

	rc := http.NewResponseController(w)
	// Each write gets its own deadline, replacing the server's per-request
	// WriteTimeout, which would end a healthy long-lived stream.
	write := func(format string, args ...any) error {
		_ = rc.SetWriteDeadline(time.Now().Add(h.writeTimeout))
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return err
		}
		return rc.Flush()
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform") // no-transform: stop proxies compressing/buffering the stream
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // disable nginx/proxy response buffering
	w.WriteHeader(http.StatusOK)
	if err := write(": connected\n\n"); err != nil {
		return
	}

	hb := time.NewTicker(inboxHeartbeat)
	defer hb.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-hb.C:
			if err := write(": ping\n\n"); err != nil {
				return
			}
		case ev, ok := <-sub.C:
			if !ok {
				// Only an evicted client is told why: it must not reconnect
				// at once (see inbox.EventEvicted). Overflow and shutdown
				// just end the stream, and the client reconnects.
				if sub.Reason() == inbox.CloseEvicted {
					_ = write("event: %s\ndata: {}\n\n", inbox.EventEvicted)
				}
				return
			}
			if err := write("event: %s\ndata: %s\n\n", ev.Type, ev.Data); err != nil {
				return
			}
		}
	}
}

// mayStream reports whether the user may stream the org's inbox: a current
// member, or a superadmin who is not one.
func (h *Handler) mayStream(ctx context.Context, userID, orgID int) (bool, error) {
	role, err := h.members.GetUserOrgRole(ctx, userID, orgID)
	switch {
	case err == nil && role != "":
		return true, nil
	case err != nil && !errors.Is(err, storage.ErrOrgUserNotFound):
		return false, err
	}
	return h.members.IsUserSuperadmin(ctx, userID)
}
