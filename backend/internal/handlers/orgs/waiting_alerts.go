package orgs

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/trakrf/platform/backend/internal/apierrors"
	"github.com/trakrf/platform/backend/internal/middleware"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/notificationdelivery"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// waitingAlerts is satisfied by *outbox.WaitingDeliveries.
type waitingAlerts interface {
	List(ctx context.Context) ([]notificationdelivery.OrgWaiting, error)
	StopOrg(ctx context.Context, orgID int) (int, error)
	StopAll(ctx context.Context) (int, error)
}

// StopWaitingAlertsResult is how many waiting alerts a stop ended.
type StopWaitingAlertsResult struct {
	Stopped int `json:"stopped"`
}

// WithWaitingAlerts enables the superadmin waiting-alerts routes. Without it
// they answer 503.
func (h *Handler) WithWaitingAlerts(w waitingAlerts) *Handler {
	h.waiting = w
	return h
}

func (h *Handler) waitingAlertsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.waiting == nil {
		httputil.WriteJSONError(w, r, http.StatusServiceUnavailable, modelerrors.ErrInternal,
			apierrors.WaitingAlertsUnavailable, middleware.GetRequestID(r.Context()))
		return false
	}
	return true
}

// @Summary List alerts waiting on a provider (superadmin)
// @Description Superadmin-only. Per org, how many alerts are waiting because
// @Description an email or SMS provider refused our own account, and since when.
// @Tags orgs,internal
// @ID orgs.admin.waitingAlerts.list
// @Produce json
// @Success 200 {object} map[string]any "data: []notificationdelivery.OrgWaiting"
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 500 {object} modelerrors.ErrorResponse
// @Failure 503 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/admin/waiting-alerts [get]
// ListWaitingAlerts lists waiting alerts per org. Authorization is enforced
// upstream by RequireSuperadmin.
func (h *Handler) ListWaitingAlerts(w http.ResponseWriter, r *http.Request) {
	if !h.waitingAlertsReady(w, r) {
		return
	}
	list, err := h.waiting.List(r.Context())
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.WaitingAlertsListFailed, middleware.GetRequestID(r.Context()))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": list})
}

// @Summary Stop every org's waiting alerts (superadmin)
// @Description Superadmin-only. Marks every alert waiting on a provider as
// @Description failed (canceled_by_admin) and cancels its job so it is never sent.
// @Tags orgs,internal
// @ID orgs.admin.waitingAlerts.stopAll
// @Produce json
// @Success 200 {object} map[string]any "data: orgs.StopWaitingAlertsResult"
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 415 {object} modelerrors.ErrorResponse "unsupported_media_type"
// @Failure 500 {object} modelerrors.ErrorResponse
// @Failure 503 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/admin/waiting-alerts/stop [post]
// StopAllWaitingAlerts stops every org's waiting alerts. Authorization is
// enforced upstream by RequireSuperadmin.
func (h *Handler) StopAllWaitingAlerts(w http.ResponseWriter, r *http.Request) {
	if !h.waitingAlertsReady(w, r) {
		return
	}
	stopped, err := h.waiting.StopAll(r.Context())
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.WaitingAlertsStopFailed, middleware.GetRequestID(r.Context()))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": StopWaitingAlertsResult{Stopped: stopped}})
}

// @Summary Stop one org's waiting alerts (superadmin)
// @Description Superadmin-only. Marks the org's alerts waiting on a provider as
// @Description failed (canceled_by_admin) and cancels their jobs so they are never sent.
// @Tags orgs,internal
// @ID orgs.admin.waitingAlerts.stopOrg
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Success 200 {object} map[string]any "data: orgs.StopWaitingAlertsResult"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 415 {object} modelerrors.ErrorResponse "unsupported_media_type"
// @Failure 500 {object} modelerrors.ErrorResponse
// @Failure 503 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/admin/orgs/{id}/waiting-alerts/stop [post]
// StopOrgWaitingAlerts stops one org's waiting alerts. Authorization is
// enforced upstream by RequireSuperadmin.
func (h *Handler) StopOrgWaitingAlerts(w http.ResponseWriter, r *http.Request) {
	id, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}
	if !h.waitingAlertsReady(w, r) {
		return
	}
	stopped, err := h.waiting.StopOrg(r.Context(), id)
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.WaitingAlertsStopFailed, middleware.GetRequestID(r.Context()))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": StopWaitingAlertsResult{Stopped: stopped}})
}
