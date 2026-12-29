package orgs

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/trakrf/platform/backend/internal/apierrors"
	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models"
	modelerrors "github.com/trakrf/platform/backend/internal/models/errors"
	"github.com/trakrf/platform/backend/internal/models/organization"
	orgsservice "github.com/trakrf/platform/backend/internal/services/orgs"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/httputil"
)

// @Summary List members of an organization
// @Tags org-members,internal
// @ID org_members.list
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Success 200 {object} map[string]any "data: []organization.Member"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id}/members [get]
// ListMembers returns all members of an organization.
func (h *Handler) ListMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	members, err := h.service.ListMembers(r.Context(), orgID)
	if err != nil {
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.MemberListFailed, middleware.GetRequestID(r.Context()))

		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"data": members})
}

// @Summary Add an existing user to an organization (superadmin only)
// @Tags org-members,internal
// @ID org_members.add
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Param request body organization.AddMemberRequest true "Account email and role"
// @Success 201 {object} map[string]any "message: Member added"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 404 {object} modelerrors.ErrorResponse "No such organization, or no account with that email"
// @Failure 409 {object} modelerrors.ErrorResponse "Already a member, or email is set up so an invitation is required"
// @Failure 415 {object} modelerrors.ErrorResponse "unsupported_media_type"
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id}/members [post]
// AddMember puts an existing user into any organization without an invitation,
// where the environment has no mail key to send one with.
// Authorization is enforced upstream by RequireSuperadmin.
func (h *Handler) AddMember(w http.ResponseWriter, r *http.Request) {
	requestID := middleware.GetRequestID(r.Context())
	orgID, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, requestID)
		return
	}

	var request organization.AddMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest, err.Error(), requestID)
		return
	}

	if err := validate.Struct(request); err != nil {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation, err.Error(), requestID)
		return
	}

	err = h.service.AddMember(r.Context(), orgID, request.Email, models.OrgRole(request.Role))
	switch {
	case err == nil:
		httputil.WriteJSON(w, http.StatusCreated, map[string]any{"message": "Member added"})
	case errors.Is(err, orgsservice.ErrInviteInstead):
		httputil.WriteJSONError(w, r, http.StatusConflict, modelerrors.ErrConflict,
			apierrors.MemberAddInviteInstead, requestID)
	case errors.Is(err, modelerrors.ErrOrgNotFound):
		httputil.Respond404(w, r, apierrors.OrgNotFound, requestID)
	case errors.Is(err, orgsservice.ErrNoAccount):
		httputil.Respond404(w, r, fmt.Sprintf(apierrors.MemberAddNoAccount, request.Email), requestID)
	case errors.Is(err, storage.ErrAlreadyOrgMember):
		httputil.WriteJSONError(w, r, http.StatusConflict, modelerrors.ErrConflict,
			fmt.Sprintf(apierrors.InvitationAlreadyMember, request.Email), requestID)
	default:
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.MemberAddFailed, requestID)
	}
}

// @Summary Update a member's role in an organization
// @Tags org-members,internal
// @ID org_members.update_role
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Param userId path int true "User id" minimum(1) format(int64)
// @Param request body organization.UpdateMemberRoleRequest true "New role"
// @Success 200 {object} map[string]any "message: Role updated"
// @Failure 400 {object} modelerrors.ErrorResponse
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 404 {object} modelerrors.ErrorResponse
// @Failure 415 {object} modelerrors.ErrorResponse "unsupported_media_type"
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id}/members/{userId} [put]
// UpdateMemberRole updates a member's role in an organization.
func (h *Handler) UpdateMemberRole(w http.ResponseWriter, r *http.Request) {
	orgID, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	userID, err := httputil.ParseSurrogateID("userId", chi.URLParam(r, "userId"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	var request organization.UpdateMemberRoleRequest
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

	role := models.OrgRole(request.Role)
	if !role.IsValid() {
		httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrValidation,
			apierrors.MemberInvalidRole, middleware.GetRequestID(r.Context()))

		return
	}

	err = h.service.UpdateMemberRole(r.Context(), orgID, userID, role)
	if err != nil {
		if err.Error() == "member not found" {
			httputil.Respond404(w, r, apierrors.MemberNotFound, middleware.GetRequestID(r.Context()))
			return
		}
		if err.Error() == "cannot demote the last admin" {
			httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
				apierrors.MemberLastAdmin, middleware.GetRequestID(r.Context()))

			return
		}
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.MemberUpdateFailed, middleware.GetRequestID(r.Context()))

		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"message": "Role updated"})
}

// @Summary Remove a member from an organization
// @Tags org-members,internal
// @ID org_members.remove
// @Accept json
// @Produce json
// @Param id path int true "Organization id" minimum(1) format(int64)
// @Param userId path int true "User id" minimum(1) format(int64)
// @Success 200 {object} map[string]any "message: Member removed"
// @Failure 400 {object} modelerrors.ErrorResponse "Self-removal or last-admin"
// @Failure 401 {object} modelerrors.ErrorResponse
// @Failure 403 {object} modelerrors.ErrorResponse
// @Failure 404 {object} modelerrors.ErrorResponse
// @Failure 500 {object} modelerrors.ErrorResponse
// @Security SessionAuth
// @Router /api/v1/orgs/{id}/members/{userId} [delete]
// RemoveMember removes a member from an organization.
func (h *Handler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	claims := middleware.GetUserClaims(r)
	if claims == nil {
		httputil.Respond401(w, r, "Session authentication required", middleware.GetRequestID(r.Context()))
		return
	}

	orgID, err := httputil.ParseSurrogateID("id", chi.URLParam(r, "id"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	userID, err := httputil.ParseSurrogateID("userId", chi.URLParam(r, "userId"))
	if err != nil {
		httputil.RespondPathParamError(w, r, err, middleware.GetRequestID(r.Context()))
		return
	}

	err = h.service.RemoveMember(r.Context(), orgID, userID, claims.UserID)
	if err != nil {
		if err.Error() == "cannot remove yourself" {
			httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
				apierrors.MemberSelfRemoval, middleware.GetRequestID(r.Context()))

			return
		}
		if err.Error() == "member not found" {
			httputil.Respond404(w, r, apierrors.MemberNotFound, middleware.GetRequestID(r.Context()))
			return
		}
		if err.Error() == "cannot remove the last admin" {
			httputil.WriteJSONError(w, r, http.StatusBadRequest, modelerrors.ErrBadRequest,
				apierrors.MemberLastAdmin, middleware.GetRequestID(r.Context()))

			return
		}
		httputil.WriteJSONError(w, r, http.StatusInternalServerError, modelerrors.ErrInternal,
			apierrors.MemberRemoveFailed, middleware.GetRequestID(r.Context()))

		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"message": "Member removed"})
}
