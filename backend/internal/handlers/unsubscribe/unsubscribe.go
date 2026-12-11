// Package unsubscribe lets someone stop, or restart, alert emails from the link
// in one of them. There is no login: the signed token is the authority, and it
// only ever reaches the address that email was sent to.
package unsubscribe

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/trakrf/platform/backend/internal/logger"
	"github.com/trakrf/platform/backend/internal/middleware"
	apierrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

const (
	pagePath     = "/api/v1/notifications/unsubscribe"
	statePath    = pagePath + "/state"
	oneClickPath = pagePath + "/one-click"
	maxBodyBytes = 4096

	scopeAsset = "asset"
	scopeOrg   = "organization"
)

// Links checks tokens. The delivery id in a token is the delivery's public id.
type Links interface {
	Verify(token string) (orgID int, deliveryID int64, ok bool)
	PageURL(token string) string
}

// Store is the part of storage these endpoints use.
type Store interface {
	GetAlertEmail(ctx context.Context, orgID int, publicID int64) (*storage.AlertEmail, error)
	GetEmailUnsubscribe(ctx context.Context, orgID int, address string, assetID int) (storage.EmailUnsubscribe, error)
	SetEmailUnsubscribed(ctx context.Context, orgID int, address string, assetID *int, off bool) error
}

type Handler struct {
	links   Links
	store   Store
	limiter *ratelimit.Limiter
}

func NewHandler(links Links, store Store, limiter *ratelimit.Limiter) *Handler {
	return &Handler{links: links, store: store, limiter: limiter}
}

// RegisterRoutes mounts the endpoints outside the login and JSON-only groups.
func (h *Handler) RegisterRoutes(r chi.Router) {
	// The page sends its token in the body, never the URL: access logs keep URLs.
	// JSON only: another site's form cannot send it without a CORS check.
	r.With(middleware.ContentType).Post(statePath, h.show)
	r.With(middleware.ContentType).Post(pagePath, h.choose)
	// A mail provider posts a form here, so any content type is accepted.
	r.Post(oneClickPath, h.oneClick)
	r.Get(oneClickPath, h.openOneClick)
}

type stateResponse struct {
	Data struct {
		Email            string `json:"email"` // masked
		AssetName        string `json:"asset_name"`
		OrganizationName string `json:"organization_name"`
		AssetOff         bool   `json:"asset_unsubscribed"`
		OrganizationOff  bool   `json:"organization_unsubscribed"`
	} `json:"data"`
}

type choiceRequest struct {
	Token        string `json:"token"`
	Scope        string `json:"scope"`
	Unsubscribed *bool  `json:"unsubscribed"`
}

// show never changes anything: mail scanners open every link.
func (h *Handler) show(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req struct {
		Token string `json:"token"`
	}
	if err := httputil.DecodeJSONStrict(r, &req); err != nil {
		httputil.RespondDecodeError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}
	if orgID, alert, ok := h.find(w, r, req.Token); ok {
		h.writeState(w, r, orgID, alert)
	}
}

func (h *Handler) choose(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req choiceRequest
	if err := httputil.DecodeJSONStrict(r, &req); err != nil {
		httputil.RespondDecodeError(w, r, err, reqID)
		return
	}
	if (req.Scope != scopeAsset && req.Scope != scopeOrg) || req.Unsubscribed == nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, apierrors.ErrBadRequest,
			"scope must be asset or organization, and unsubscribed must be true or false", reqID)
		return
	}
	orgID, alert, ok := h.find(w, r, req.Token)
	if !ok {
		return
	}
	var assetID *int
	if req.Scope == scopeAsset {
		assetID = &alert.AssetID
	}
	if err := h.store.SetEmailUnsubscribed(r.Context(), orgID, alert.Address, assetID, *req.Unsubscribed); err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeState(w, r, orgID, alert)
}

// oneClick is the mail provider's own Unsubscribe button. It offers no choice,
// so it stops every alert email from the org.
func (h *Handler) oneClick(w http.ResponseWriter, r *http.Request) {
	orgID, alert, ok := h.find(w, r, r.URL.Query().Get("token"))
	if !ok {
		return
	}
	if err := h.store.SetEmailUnsubscribed(r.Context(), orgID, alert.Address, nil, true); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) openOneClick(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, h.links.PageURL(r.URL.Query().Get("token")), http.StatusSeeOther)
}

// find resolves a token to its email, or writes the response and returns false.
// A forged token and a deleted email get the same answer.
func (h *Handler) find(w http.ResponseWriter, r *http.Request, token string) (int, *storage.AlertEmail, bool) {
	w.Header().Set("Cache-Control", "no-store")
	reqID := middleware.GetRequestID(r.Context())
	orgID, deliveryID, ok := h.links.Verify(token)
	if !ok {
		httputil.Respond404(w, r, "This unsubscribe link is not valid", reqID)
		return 0, nil, false
	}
	// Limited per email, not per caller: a mail provider sends many people's
	// requests from the same few addresses.
	if d := h.limiter.Allow(strconv.FormatInt(deliveryID, 10)); !d.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(d.RetryAfter.Seconds())))))
		httputil.WriteJSONError(w, r, http.StatusTooManyRequests, apierrors.ErrRateLimited,
			"Too many requests for this link. Try again shortly", reqID)
		return 0, nil, false
	}
	alert, err := h.store.GetAlertEmail(r.Context(), orgID, deliveryID)
	if err != nil {
		h.fail(w, r, err)
		return 0, nil, false
	}
	if alert == nil {
		httputil.Respond404(w, r, "This unsubscribe link is not valid", reqID)
		return 0, nil, false
	}
	return orgID, alert, true
}

func (h *Handler) writeState(w http.ResponseWriter, r *http.Request, orgID int, alert *storage.AlertEmail) {
	off, err := h.store.GetEmailUnsubscribe(r.Context(), orgID, alert.Address, alert.AssetID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var resp stateResponse
	resp.Data.Email = maskEmail(alert.Address)
	resp.Data.AssetName = alert.AssetName
	resp.Data.OrganizationName = alert.OrgName
	resp.Data.AssetOff = off.Asset
	resp.Data.OrganizationOff = off.Org
	httputil.WriteJSON(w, http.StatusOK, resp)
}

// fail logs the cause, which storage keeps free of addresses, and answers 500
// so a mail provider tries again.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	reqID := middleware.GetRequestID(r.Context())
	logger.Get().Error().Err(err).Str("request_id", reqID).Msg("unsubscribe request failed")
	httputil.WriteJSONError(w, r, http.StatusInternalServerError, apierrors.ErrInternal,
		"Could not update your alerts. Try again", reqID)
}

// maskEmail keeps enough for the owner to recognise: o***@example.com.
func maskEmail(address string) string {
	at := strings.LastIndex(address, "@")
	if at < 0 {
		return "***"
	}
	first, size := utf8.DecodeRuneInString(address[:at])
	if size == 0 || size == at {
		return "***" + address[at:]
	}
	return string(first) + "***" + address[at:]
}
