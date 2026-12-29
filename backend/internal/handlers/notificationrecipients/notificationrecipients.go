// Package notificationrecipients serves org-scoped notification contacts, the
// asset subscriptions that link them, the history of alerts sent to them, and
// each member's own in-app alerts.
// Session-authenticated management endpoints, not part of the public API.
package notificationrecipients

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/notificationrecipient"
	"github.com/trakrf/platform/backend/internal/notification/inbox"
	"github.com/trakrf/platform/backend/internal/notification/phone"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

var validate = func() *validator.Validate {
	v := validator.New()
	v.RegisterTagNameFunc(httputil.JSONTagNameFunc)
	httputil.RegisterCustomValidations(v)
	return v
}()

type Handler struct {
	storage     *storage.Storage
	phoneRegion string
	inbox       *inbox.Broker // nil: no inbox stream route
	members     orgMembers
	// writeTimeout bounds each inbox stream write; a test shortens it.
	writeTimeout time.Duration
}

// NewHandler takes the region assumed for phone numbers entered without a
// country code: the same one the delivery planner uses (TRA-1300).
func NewHandler(storage *storage.Storage, phoneRegion string) *Handler {
	return &Handler{storage: storage, phoneRegion: phoneRegion}
}

const invalidPhoneDetail = "phone must be a valid phone number in E.164 format, e.g. +15551234567"

// normalizePhone rewrites a submitted phone number to E.164 in place, so one
// number is stored one way and the per-org unique index cannot be dodged by
// formatting it differently (TRA-1300). Nil is left alone.
func normalizePhone(p *string, region string) error {
	if p == nil {
		return nil
	}
	e164, err := phone.NormalizeE164(*p, region)
	if err != nil {
		return err
	}
	*p = e164
	return nil
}

// respondPhone writes the error response for a failed normalizePhone. An
// unknown region is a server misconfiguration, not the caller's fault.
func respondPhone(w http.ResponseWriter, r *http.Request, err error, reqID string) {
	if errors.Is(err, phone.ErrInvalidNumber) {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation, invalidPhoneDetail, reqID)
		return
	}
	httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal, "phone region is misconfigured", reqID)
}

type dataResponse[T any] struct {
	Data T `json:"data"`
}

// RegisterRoutes mounts inside the session-auth group. Mutations are paid,
// reads are open, matching the other asset-adjacent management surfaces.
// Subscriptions have no DELETE: they are switched off with PATCH is_active
// false, so the record of who was subscribed is kept.
func (h *Handler) RegisterRoutes(r chi.Router, paidGate func(http.Handler) http.Handler) {
	// A recipient keeps getting alerts after the token that added it expires, and
	// a deleted one stops, so neither an old session nor a removed member may do
	// either.
	fresh := middleware.RequireFreshSession(h.storage)
	member := middleware.RequireCurrentOrgRole(h.storage, models.RoleViewer)
	r.Get("/api/v1/notification-recipients", h.ListRecipients)
	r.With(fresh, member, paidGate).Post("/api/v1/notification-recipients", h.CreateRecipient)
	r.Get("/api/v1/notification-recipients/{recipient_id}", h.GetRecipient)
	r.With(fresh, member, paidGate).Patch("/api/v1/notification-recipients/{recipient_id}", h.UpdateRecipient)
	r.With(fresh, member, paidGate).Delete("/api/v1/notification-recipients/{recipient_id}", h.DeleteRecipient)

	r.Get("/api/v1/assets/{asset_id}/notification-subscriptions", h.ListSubscriptions)
	r.With(fresh, member, paidGate).Post("/api/v1/assets/{asset_id}/notification-subscriptions", h.CreateSubscription)
	r.With(fresh, member, paidGate).Patch("/api/v1/assets/{asset_id}/notification-subscriptions/{subscription_id}", h.UpdateSubscription)

	// The member's own in-app alerts. Read state is not a paid mutation and
	// outlasts no token, so neither paidGate nor a fresh session applies.
	r.With(member).Get("/api/v1/notification-inbox", h.ListInbox)
	r.With(member).Post("/api/v1/notification-inbox/view-all", h.ViewAllInbox)
	r.With(member).Post("/api/v1/notification-inbox/{id}/view", h.ViewInboxItem)

	r.Get("/api/v1/notification-alerts", h.ListAlerts)

	// A read, like the other streams: open to every member, not paid-gated.
	if h.inbox != nil {
		r.Get("/api/v1/notification-inbox/stream", h.InboxStream)
	}
}

func (h *Handler) ListRecipients(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	items, err := h.storage.ListNotificationRecipients(r.Context(), orgID)
	if err != nil {
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, dataResponse[[]notificationrecipient.RecipientWithCount]{Data: items})
}

func (h *Handler) CreateRecipient(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	var req notificationrecipient.CreateRecipientRequest
	if err := httputil.DecodeJSONStrict(r, &req); err != nil {
		httputil.RespondDecodeError(w, r, err, reqID)
		return
	}
	if err := validate.Struct(req); err != nil {
		httputil.RespondValidationError(w, r, err, reqID)
		return
	}
	if req.Email == nil && req.Phone == nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation, "email or phone is required", reqID)
		return
	}
	if err := normalizePhone(req.Phone, h.phoneRegion); err != nil {
		respondPhone(w, r, err, reqID)
		return
	}
	rec, err := h.storage.CreateNotificationRecipient(r.Context(), orgID, req)
	if err != nil {
		h.respondStorage(w, r, err, reqID)
		return
	}
	w.Header().Set("Location", "/api/v1/notification-recipients/"+strconv.Itoa(rec.ID))
	httputil.WriteJSON(w, http.StatusCreated, dataResponse[notificationrecipient.Recipient]{Data: *rec})
}

func (h *Handler) GetRecipient(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	id, err := httputil.ParseSurrogateID("recipient_id", chi.URLParam(r, "recipient_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	rec, err := h.storage.GetNotificationRecipient(r.Context(), orgID, id)
	if err != nil {
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	if rec == nil {
		httputil.Respond404(w, r, "notification recipient not found", reqID)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, dataResponse[notificationrecipient.RecipientWithCount]{Data: *rec})
}

func (h *Handler) UpdateRecipient(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	id, err := httputil.ParseSurrogateID("recipient_id", chi.URLParam(r, "recipient_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	var req notificationrecipient.UpdateRecipientRequest
	if err := httputil.DecodeJSONStrict(r, &req); err != nil {
		httputil.RespondDecodeError(w, r, err, reqID)
		return
	}
	if err := validate.Struct(req); err != nil {
		httputil.RespondValidationError(w, r, err, reqID)
		return
	}
	if err := normalizePhone(req.Phone, h.phoneRegion); err != nil {
		respondPhone(w, r, err, reqID)
		return
	}
	rec, err := h.storage.UpdateNotificationRecipient(r.Context(), orgID, id, req)
	if err != nil {
		h.respondStorage(w, r, err, reqID)
		return
	}
	if rec == nil {
		httputil.Respond404(w, r, "notification recipient not found", reqID)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, dataResponse[notificationrecipient.Recipient]{Data: *rec})
}

func (h *Handler) DeleteRecipient(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	id, err := httputil.ParseSurrogateID("recipient_id", chi.URLParam(r, "recipient_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	ok, err := h.storage.DeleteNotificationRecipient(r.Context(), orgID, id)
	if err != nil {
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	if !ok {
		httputil.Respond404(w, r, "notification recipient not found", reqID)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ListSubscriptions(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	assetID, err := httputil.ParseSurrogateID("asset_id", chi.URLParam(r, "asset_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	items, err := h.storage.ListAssetNotificationSubscriptions(r.Context(), orgID, assetID)
	if err != nil {
		httputil.RespondStorageError(w, r, err, reqID)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, dataResponse[[]notificationrecipient.Subscription]{Data: items})
}

func (h *Handler) CreateSubscription(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	assetID, err := httputil.ParseSurrogateID("asset_id", chi.URLParam(r, "asset_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	var req notificationrecipient.CreateSubscriptionRequest
	if err := httputil.DecodeJSONStrict(r, &req); err != nil {
		httputil.RespondDecodeError(w, r, err, reqID)
		return
	}
	if err := validate.Struct(req); err != nil {
		httputil.RespondValidationError(w, r, err, reqID)
		return
	}
	channel := notificationrecipient.ChannelEmail
	if req.Channel != nil {
		channel = *req.Channel
	}
	sub, created, err := h.storage.CreateAssetNotificationSubscription(r.Context(), orgID, assetID, req.RecipientID, channel)
	if err != nil {
		h.respondStorage(w, r, err, reqID)
		return
	}
	// Subscribing is idempotent: an existing subscription is switched back on
	// and returned with 200 rather than rejected as a duplicate.
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	w.Header().Set("Location", "/api/v1/assets/"+strconv.Itoa(assetID)+"/notification-subscriptions/"+strconv.Itoa(sub.ID))
	httputil.WriteJSON(w, status, dataResponse[notificationrecipient.Subscription]{Data: *sub})
}

func (h *Handler) UpdateSubscription(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.GetRequestID(r.Context())
	orgID, err := middleware.GetRequestOrgID(r)
	if err != nil {
		httputil.RespondMissingOrgContext(w, r, reqID)
		return
	}
	assetID, err := httputil.ParseSurrogateID("asset_id", chi.URLParam(r, "asset_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	subID, err := httputil.ParseSurrogateID("subscription_id", chi.URLParam(r, "subscription_id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, reqID)
		return
	}
	var req notificationrecipient.UpdateSubscriptionRequest
	if err := httputil.DecodeJSONStrict(r, &req); err != nil {
		httputil.RespondDecodeError(w, r, err, reqID)
		return
	}
	if err := validate.Struct(req); err != nil {
		httputil.RespondValidationError(w, r, err, reqID)
		return
	}
	sub, err := h.storage.UpdateAssetNotificationSubscription(r.Context(), orgID, assetID, subID, req)
	if err != nil {
		h.respondStorage(w, r, err, reqID)
		return
	}
	if sub == nil {
		httputil.Respond404(w, r, "notification subscription not found", reqID)
		return
	}
	httputil.WriteJSON(w, http.StatusOK, dataResponse[notificationrecipient.Subscription]{Data: *sub})
}

// Shown to the operator as is. Neither echoes the address.
const (
	bouncedDetail    = "Email to this address bounced. Check the address, or use a different one."
	complainedDetail = "This address marked an alert email as spam, so alert emails cannot be sent to it."
)

// unsubscribedDetail is shown to the operator as is. Product decision: an
// operator can never undo a person's own unsubscribe.
const unsubscribedDetail = "This person unsubscribed from these alerts. Only they can turn them back on."

// respondStorage maps the subscription sentinels to 404/400/409 and defers
// everything else, including SQLSTATE 23505 on duplicate contacts, to the
// shared storage-error mapper (409 conflict), as when a channel change would
// duplicate another of the recipient's subscriptions on the asset.
func (h *Handler) respondStorage(w http.ResponseWriter, r *http.Request, err error, reqID string) {
	switch {
	case errors.Is(err, storage.ErrNotificationRecipientNotFound):
		httputil.Respond404(w, r, "notification recipient not found", reqID)
	case errors.Is(err, storage.ErrSubscriptionAssetNotFound):
		httputil.Respond404(w, r, "asset not found", reqID)
	case errors.Is(err, storage.ErrChannelContactMismatch):
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation, err.Error(), reqID)
	case errors.Is(err, storage.ErrRecipientUnsubscribed):
		httputil.WriteJSONError(w, r, http.StatusConflict, modelerrors.ErrConflict, unsubscribedDetail, reqID)
	case errors.Is(err, storage.ErrRecipientEmailBounced):
		httputil.WriteJSONError(w, r, http.StatusConflict, modelerrors.ErrConflict, bouncedDetail, reqID)
	case errors.Is(err, storage.ErrRecipientEmailComplained):
		httputil.WriteJSONError(w, r, http.StatusConflict, modelerrors.ErrConflict, complainedDetail, reqID)
	default:
		httputil.RespondStorageError(w, r, err, reqID)
	}
}
