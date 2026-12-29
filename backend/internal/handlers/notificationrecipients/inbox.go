package notificationrecipients

import (
	"errors"
	"math"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
	"github.com/trakrf/platform/backend/internal/middleware"
	apierrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/notificationinbox"
	"github.com/trakrf/platform/backend/internal/models/shared"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

const (
	defaultInboxPerPage = 20
	maxInboxPerPage     = 100
)

type listInboxResponse struct {
	Data        []notificationinbox.Item `json:"data"`
	Pagination  shared.Pagination        `json:"pagination"`
	UnreadCount int                      `json:"unread_count"`
}

// ListInbox returns the caller's in-app alerts in their current org, newest
// first, paginated by page and per_page, with how many are unread.
func (h *Handler) ListInbox(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, userID, ok := inboxCaller(w, r, reqID)
	if !ok {
		return
	}
	if err := httputil.RejectUnknownQueryParams(r, "page", "per_page"); err != nil {
		httputil.RespondListParamError(w, r, err, reqID)
		return
	}
	page, perPage, err := parseInboxQuery(r.URL.Query())
	if err != nil {
		httputil.RespondListParamError(w, r, err, reqID)
		return
	}
	items, total, unread, err := h.storage.ListNotificationInbox(r.Context(), orgID, userID, perPage, (page-1)*perPage)
	if err != nil {
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, listInboxResponse{
		Data:        items,
		Pagination:  shared.Pagination{Page: page, PerPage: perPage, Total: total},
		UnreadCount: unread,
	})
}

// ViewInboxItem marks one of the caller's alerts viewed. Viewing it again
// succeeds and keeps the first view time. Any other id is 404, whoever it
// belongs to. The request body is ignored.
func (h *Handler) ViewInboxItem(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, userID, ok := inboxCaller(w, r, reqID)
	if !ok {
		return
	}
	if err := httputil.RejectUnknownQueryParams(r); err != nil {
		httputil.RespondListParamError(w, r, err, reqID)
		return
	}
	id, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	// The returned "changed" is what a live update to the member's other
	// tabs will be sent on.
	if _, err := h.storage.MarkNotificationInboxItemViewed(r.Context(), orgID, userID, int64(id)); err != nil {
		if errors.Is(err, notificationinbox.ErrItemNotFound) {
			httputil.Respond404(w, r, "notification not found", reqID)
			return
		}
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ViewAllInbox marks every unread alert of the caller's in their current org
// viewed. An alert that arrives afterwards stays unread. The request body is
// ignored.
func (h *Handler) ViewAllInbox(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, userID, ok := inboxCaller(w, r, reqID)
	if !ok {
		return
	}
	if err := httputil.RejectUnknownQueryParams(r); err != nil {
		httputil.RespondListParamError(w, r, err, reqID)
		return
	}
	if _, err := h.storage.MarkAllNotificationInboxViewed(r.Context(), orgID, userID); err != nil {
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// inboxCaller returns the session user and their current org, or writes the
// error response. The inbox belongs to a person, so an API key, which has no
// user, never reaches it: the session routes refuse its token.
func inboxCaller(w http.ResponseWriter, r *http.Request, reqID string) (orgID, userID int, ok bool) {
	claims := middleware.GetUserClaims(r)
	if claims == nil {
		httputil.Respond401(w, r, "Session authentication required", reqID)
		return 0, 0, false
	}
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return 0, 0, false
	}
	return orgID, claims.UserID, true
}

// parseInboxQuery validates page and per_page and reports every failure at
// once as a *httputil.ListParamError.
func parseInboxQuery(q url.Values) (int, int, error) {
	var fields []apierrors.FieldError
	intParam := func(field string, def int, max int64) int {
		if !q.Has(field) {
			return def
		}
		n, err := httputil.ParsePathInt(field, q.Get(field), 1, max)
		if err != nil {
			var fpe *httputil.FieldParamError
			if errors.As(err, &fpe) {
				fields = append(fields, fpe.FieldError)
			}
			return def
		}
		return n
	}
	page := intParam("page", 1, math.MaxInt32)
	perPage := intParam("per_page", defaultInboxPerPage, maxInboxPerPage)
	if len(fields) > 0 {
		return 0, 0, &httputil.ListParamError{Fields: fields}
	}
	return page, perPage, nil
}
