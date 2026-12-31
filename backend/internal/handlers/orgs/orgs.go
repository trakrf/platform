package orgs

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
	"github.com/trakrf/platform/backend/internal/apierrors"
	"github.com/trakrf/platform/backend/internal/middleware"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/organization"
	"github.com/trakrf/platform/backend/internal/ratelimit"
	orgsservice "github.com/trakrf/platform/backend/internal/services/orgs"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// tokenMinter is the subset of *services/auth.Service that this handler
// uses to mint an access+refresh pair when switching org context. Declared
// as an interface so tests that don't exercise SetCurrentOrg can pass nil.
type tokenMinter interface {
	MintTokenPair(ctx context.Context, userID int, email string, orgID *int, userAgent, ip string, proof storage.SessionProof, generateJWT func(int, string, *int, time.Time) (string, error)) (accessToken, refreshSecret string, expiresIn int, err error)
}

var validate = func() *validator.Validate {
	v := validator.New()
	v.RegisterTagNameFunc(httputil.JSONTagNameFunc)
	return v
}()

type Handler struct {
	storage *storage.Storage
	service *orgsservice.Service
	minter  tokenMinter
	waiting waitingAlerts
	// createLimit caps POST /api/v1/orgs per user; nil means no cap.
	createLimit *ratelimit.Limiter
}

// NewHandler constructs an orgs HTTP handler. minter is used by SetCurrentOrg
// to issue a fresh access+refresh pair scoped to the newly-selected org. It
// may be nil for test fixtures that do not exercise SetCurrentOrg.
func NewHandler(storage *storage.Storage, service *orgsservice.Service, minter tokenMinter) *Handler {
	return &Handler{storage: storage, service: service, minter: minter}
}

// WithCreateLimit caps how many orgs one user can create. Only a creation is
// charged (a taken name or a bad request is not), and deleting an org does not
// give the slot back: the cap counts creations, not orgs held.
func (h *Handler) WithCreateLimit(lim *ratelimit.Limiter) *Handler {
	h.createLimit = lim
	return h
}

// @Summary List organizations the authenticated user belongs to
// @Tags orgs,internal
// @ID orgs.list
// @Accept json
// @Produce json
// @Success 200 {object} map[string]any "data: []organization.Organization"
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs [get]
// List returns all organizations the authenticated user belongs to.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	claims := middleware.GetUserClaims(r)
	if claims == nil {
		httputil.Respond401(w, r, "Session authentication required", middleware.GetRequestID(r.Context()))
		return
	}

	orgs, err := h.storage.ListUserOrgs(r.Context(), claims.UserID)
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.OrgListFailed, middleware.GetRequestID(r.Context()))

		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": orgs})
}

// @Summary Create a new organization
// @Description Creates a team organization with the caller as admin. SPA-only — integrators have a fixed org scoped to their API key.
// @Tags orgs,internal
// @ID orgs.create
// @Accept json
// @Produce json
// @Param request body organization.CreateOrganizationRequest true "Organization to create"
// @Success 201 {object} map[string]any "data: organization.Organization"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 409 {object} modelerrors.ErrorResponse "Identifier already taken"
// @Failure 415 {object} modelerrors.ErrorResponse "unsupported_media_type"
// @Failure 500 {object} modelerrors.ErrorResponse
// @Failure 429 {object} modelerrors.ErrorResponse "rate_limited"
// @Security SessionAuth
// @Router /api/v1/orgs [post]
// Create creates a new team organization with the creator as admin.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	claims := middleware.GetUserClaims(r)
	if claims == nil {
		httputil.Respond401(w, r, "Session authentication required", middleware.GetRequestID(r.Context()))
		return
	}

	var request organization.CreateOrganizationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
			err.Error(), middleware.GetRequestID(r.Context()))

		return
	}

	if err := validate.Struct(request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation,
			err.Error(), middleware.GetRequestID(r.Context()))

		return
	}

	org, err := h.service.CreateOrgWithAdmin(r.Context(), request.Name, claims.UserID, claims.Email)
	if err != nil {
		if err.Error() == "organization identifier already taken" {
			httputil.WriteJSONError(w, r, http.StatusConflict, modelerrors.ErrConflict,
				"Organization identifier already taken", middleware.GetRequestID(r.Context()))

			return
		}
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.OrgCreateFailed, middleware.GetRequestID(r.Context()))

		return
	}

	w.Header().Set("Location", "/api/v1/orgs/"+strconv.Itoa(org.ID))
	httputil.WriteJSON(w, http.StatusCreated, map[string]any{"data": org})
}

// @Summary Get an organization by id
// @Tags orgs,internal
// @ID orgs.get
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Success 200 {object} map[string]any "data: organization.Organization"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 404 {object} modelerrors.ErrorResponse
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id} [get]
// Get returns a single organization by ID.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	org, err := h.storage.GetOrganizationByID(r.Context(), id)
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.OrgGetFailed, middleware.GetRequestID(r.Context()))

		return
	}

	if org == nil {
		httputil.Respond404(w, r, apierrors.OrgNotFound, middleware.GetRequestID(r.Context()))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": org})
}

// @Summary Update an organization's name
// @Tags orgs,internal
// @ID orgs.update
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Param request body organization.UpdateOrganizationRequest true "Update payload"
// @Success 200 {object} map[string]any "data: organization.Organization"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 404 {object} modelerrors.ErrorResponse
// @Failure 415 {object} modelerrors.ErrorResponse "unsupported_media_type"
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id} [put]
// Update updates an organization's name.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	id, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	var request organization.UpdateOrganizationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
			err.Error(), middleware.GetRequestID(r.Context()))

		return
	}

	if err := validate.Struct(request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation,
			err.Error(), middleware.GetRequestID(r.Context()))

		return
	}

	org, err := h.storage.UpdateOrganization(r.Context(), id, request)
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.OrgUpdateFailed, middleware.GetRequestID(r.Context()))

		return
	}

	if org == nil {
		httputil.Respond404(w, r, apierrors.OrgUpdateNotFound, middleware.GetRequestID(r.Context()))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": org})
}

// @Summary Soft-delete an organization
// @Description Requires the caller to repeat the organization name as a confirmation in the request body.
// @Tags orgs,internal
// @ID orgs.delete
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Param request body organization.DeleteOrganizationRequest true "Confirmation payload"
// @Success 200 {object} map[string]any "message: Organization deleted"
// @Failure 400 {object} modelerrors.ErrorResponse "Name mismatch or invalid id"
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 404 {object} modelerrors.ErrorResponse
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id} [delete]
// Delete soft-deletes an organization after confirming the name matches.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	claims := middleware.GetUserClaims(r)
	if claims == nil {
		httputil.Respond401(w, r, "Session authentication required", middleware.GetRequestID(r.Context()))
		return
	}

	id, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	var request organization.DeleteOrganizationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
			err.Error(), middleware.GetRequestID(r.Context()))

		return
	}

	err = h.service.DeleteOrgWithConfirmation(r.Context(), id, request.ConfirmName, claims.Email)
	if err != nil {
		if err.Error() == "organization name does not match" {
			httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
				apierrors.OrgDeleteNameMismatch, middleware.GetRequestID(r.Context()))

			return
		}
		if err.Error() == "organization not found" {
			httputil.Respond404(w, r, apierrors.OrgDeleteNotFound, middleware.GetRequestID(r.Context()))
			return
		}
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.OrgDeleteFailed, middleware.GetRequestID(r.Context()))

		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"message": "Organization deleted"})
}

// routeStore is what the gates on these routes read.
type routeStore interface {
	middleware.OrgRoleStore
	middleware.SessionStore
}

// RegisterRoutes registers org endpoints on the given router.
// NOTE: API-key endpoints are registered separately via RegisterAPIKeyRoutes —
// they live under EitherAuth because they accept api-key auth, not just session.
//
// TRA-604: routes are registered flat with absolute paths (no r.Route(...)
// sub-router mount). Mounting via r.Route(...) inside an r.Group(...) with
// r.Use(middleware.Auth) caused wrong-method requests to emit 401 instead of
// 405, because group middleware wraps the entire sub-router mount before
// chi's MethodNotAllowed determination runs. Flat registration keeps each
// method registered at the parent mux level so wrong methods short-circuit
// to the root MethodNotAllowed handler without auth running.
//
// capGate is middleware.RequireCap(store)(capability.Geofence) (TRA-1025); it
// gates only the geofence-defaults pair below. Org/member/invitation
// management is base platform surface and is never capability-gated.
func (h *Handler) RegisterRoutes(r chi.Router, store routeStore, capGate func(http.Handler) http.Handler) {
	member := middleware.RequireOrgMember(store)
	admin := middleware.RequireOrgAdmin(store)
	superadmin := middleware.RequireSuperadmin(store)
	fresh := middleware.RequireFreshSession(store)

	// Public routes (any authenticated user)
	r.Get("/api/v1/orgs", h.List)
	r.With(fresh, middleware.AbuseLimitOnSuccess(h.createLimit, "org-create", middleware.BySessionUser)).Post("/api/v1/orgs", h.Create)

	// Superadmin-only cross-org surfaces (TRA-949). Gated strictly on
	// is_superadmin — these bypass the member-of-org scope so an operator can
	// reach ANY org. NOT behind the entitlement 402 gate (paidGate is threaded
	// only into the paid-mutation handlers), so a superadmin can re-enable a
	// lapsed org.
	r.With(superadmin).Get("/api/v1/admin/orgs", h.ListAllOrgs)
	r.With(fresh, superadmin).Patch("/api/v1/orgs/{id}/entitlement", h.UpdateEntitlement)

	// Capability grant management (TRA-1027 / ADR 0002). Superadmin-only, and
	// deliberately NOT capability-gated itself: the surface that grants a
	// capability can never require one. Like entitlement, these sit outside the
	// 402 paidGate so an operator can provision a lapsed org.
	r.With(superadmin).Get("/api/v1/orgs/{id}/capabilities", h.GetOrgCapabilities)
	r.With(fresh, superadmin).Put("/api/v1/orgs/{id}/capabilities", h.SetOrgCapabilities)

	// Alerts waiting because a provider refused our own account. Only a
	// superadmin may stop them, for one org or all; outside the 402 gate like
	// the rest of this block.
	r.With(superadmin).Get("/api/v1/admin/waiting-alerts", h.ListWaitingAlerts)
	r.With(fresh, superadmin).Post("/api/v1/admin/waiting-alerts/stop", h.StopAllWaitingAlerts)
	r.With(fresh, superadmin).Post("/api/v1/admin/orgs/{id}/waiting-alerts/stop", h.StopOrgWaitingAlerts)

	// Protected routes (require org membership/admin)
	r.With(member).Get("/api/v1/orgs/{id}", h.Get)
	r.With(admin).Put("/api/v1/orgs/{id}", h.Update)
	r.With(fresh, admin).Delete("/api/v1/orgs/{id}", h.Delete)

	// Geofence tuning defaults (TRA-955), internal-only. Read by any member;
	// write is admin-only (org-wide blast radius, same tier as PUT /orgs/{id}).
	//
	// TRA-1025: the org-tier slice of the geofence surface, so it carries the
	// geofence capability gate. capGate precedes the role gate — an org that
	// never licensed geofence gets capability_required regardless of whether
	// the caller is an admin (ADR 0002 §"Backend enforcement" ordering).
	//
	// NOTE: capGate resolves the org from the session's current org, while
	// member/admin resolve it from {id}. A user who belongs to two orgs can
	// therefore satisfy the capability check with org A's grant while acting on
	// org B — the role gate still applies, so the exposure is limited to
	// geofence tuning defaults of an org they already administer. Left as-is
	// because a path-param-aware gate would be a second RequireCap contract;
	// revisit if a gated surface ever carries a {id} path param with real
	// blast radius.
	r.With(capGate, member).Get("/api/v1/orgs/{id}/geofence-defaults", h.GetGeofenceDefaults)
	r.With(capGate, admin).Patch("/api/v1/orgs/{id}/geofence-defaults", h.PatchGeofenceDefaults)

	// Member management routes
	r.With(member).Get("/api/v1/orgs/{id}/members", h.ListMembers)
	// Superadmin only: org admins invite, so nobody is put into an org by a stranger.
	r.With(fresh, superadmin).Post("/api/v1/orgs/{id}/members", h.AddMember)
	r.With(admin, fresh).Put("/api/v1/orgs/{id}/members/{userId}", h.UpdateMemberRole)
	r.With(fresh, admin).Delete("/api/v1/orgs/{id}/members/{userId}", h.RemoveMember)

	// Invitation routes (admin only)
	r.With(admin).Get("/api/v1/orgs/{id}/invitations", h.ListInvitations)
	r.With(admin, fresh).Post("/api/v1/orgs/{id}/invitations", h.CreateInvitation)
	r.With(fresh, admin).Delete("/api/v1/orgs/{id}/invitations/{inviteId}", h.CancelInvitation)
	r.With(admin, fresh).Post("/api/v1/orgs/{id}/invitations/{inviteId}/resend", h.ResendInvitation)
}

// RegisterAPIKeyRoutes registers the /api/v1/orgs/{id}/api-keys endpoints.
// Registered SEPARATELY from RegisterRoutes because these routes accept api-key
// auth via keys:admin scope — they must live under an EitherAuth group, not
// the session-only middleware.Auth group used by the rest of the org subtree.
//
// TRA-604: flat registration (no r.Route(...) sub-router mount) so wrong-method
// requests short-circuit to chi's MethodNotAllowed before EitherAuth runs.
func (h *Handler) RegisterAPIKeyRoutes(r chi.Router, store middleware.OrgRoleStore) {
	gate := middleware.RequireOrgAdminOrKeysAdmin(store)
	fresh := middleware.RequireFreshSession(h.storage)
	r.With(gate, fresh).Post("/api/v1/orgs/{id}/api-keys", h.CreateAPIKey)
	r.With(gate).Get("/api/v1/orgs/{id}/api-keys", h.ListAPIKeys)
	r.With(gate, fresh).Delete("/api/v1/orgs/{id}/api-keys/by-jti/{jti}", h.RevokeAPIKeyByJTI)
	r.With(gate, fresh).Delete("/api/v1/orgs/{id}/api-keys/{key_id}", h.RevokeAPIKey)
}
