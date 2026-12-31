import { apiClient } from './client';
import { TOKEN_TIMEOUT } from '@/lib/auth/tokenQueue';
import type {
  UserProfile,
  Organization,
  CreateOrgRequest,
  CreateOrgResponse,
  SetCurrentOrgRequest,
  OrgMember,
  Invitation,
  AcceptInvitationResponse,
  GeofenceDefaults,
  GeofenceDefaultsView,
  AdminOrgListItem,
  UpdateEntitlementRequest,
  OrgCapabilitiesView,
  SetOrgCapabilitiesRequest,
  WaitingAlertsOrg,
  StopWaitingAlertsResult,
} from '../../types/org';

export interface MessageResponse {
  message: string;
}

export interface SetCurrentOrgResponse {
  message: string;
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

export const orgsApi = {
  // Profile
  getProfile: () => apiClient.get<{ data: UserProfile }>('/users/me'),

  // Org CRUD
  get: (orgId: number) => apiClient.get<{ data: Organization }>(`/orgs/${orgId}`),

  create: (data: CreateOrgRequest) =>
    apiClient.post<CreateOrgResponse>('/orgs', data),

  update: (orgId: number, data: { name: string }) =>
    apiClient.put<{ data: Organization }>(`/orgs/${orgId}`, data),

  delete: (orgId: number, confirmName: string) =>
    apiClient.delete<MessageResponse>(`/orgs/${orgId}`, {
      data: { confirm_name: confirmName },
    }),

  // Org switching
  setCurrentOrg: (data: SetCurrentOrgRequest) =>
    apiClient.post<SetCurrentOrgResponse>('/users/me/current-org', data, TOKEN_TIMEOUT),

  // Members (Phase 3b)
  listMembers: (orgId: number) =>
    apiClient.get<{ data: OrgMember[] }>(`/orgs/${orgId}/members`),

  // Superadmin-only: adds an existing account directly, no invitation email.
  addMember: (orgId: number, email: string, role: string) =>
    apiClient.post<MessageResponse>(`/orgs/${orgId}/members`, { email, role }),

  updateMemberRole: (orgId: number, userId: number, role: string) =>
    apiClient.put<MessageResponse>(`/orgs/${orgId}/members/${userId}`, { role }),

  removeMember: (orgId: number, userId: number) =>
    apiClient.delete<MessageResponse>(`/orgs/${orgId}/members/${userId}`),

  // Invitations (Phase 3c)
  listInvitations: (orgId: number) =>
    apiClient.get<{ data: Invitation[] }>(`/orgs/${orgId}/invitations`),

  createInvitation: (orgId: number, email: string, role: string) =>
    apiClient.post<{ data: Invitation }>(`/orgs/${orgId}/invitations`, { email, role }),

  cancelInvitation: (orgId: number, inviteId: number) =>
    apiClient.delete<MessageResponse>(`/orgs/${orgId}/invitations/${inviteId}`),

  resendInvitation: (orgId: number, inviteId: number) =>
    apiClient.post<MessageResponse>(`/orgs/${orgId}/invitations/${inviteId}/resend`, {}),

  // Accept invitation (auth endpoint)
  acceptInvitation: (token: string) =>
    apiClient.post<{ data: AcceptInvitationResponse }>('/auth/accept-invite', { token }),

  // Geofence tuning defaults (TRA-955), internal-only. Read by any member;
  // write is admin-only.
  getGeofenceDefaults: (orgId: number) =>
    apiClient.get<{ data: GeofenceDefaultsView }>(`/orgs/${orgId}/geofence-defaults`),

  updateGeofenceDefaults: (orgId: number, body: GeofenceDefaults) =>
    apiClient.patch<{ data: GeofenceDefaultsView }>(`/orgs/${orgId}/geofence-defaults`, body, {
      headers: { 'Content-Type': 'application/json' },
    }),

  // Superadmin-only cross-org controls (TRA-949). Backend gates these strictly
  // on is_superadmin; a non-superadmin gets 403.
  listAllOrgs: () =>
    apiClient.get<{ data: AdminOrgListItem[] }>('/admin/orgs'),

  updateEntitlement: (orgId: number, body: UpdateEntitlementRequest) =>
    apiClient.patch<{ data: Organization }>(`/orgs/${orgId}/entitlement`, body, {
      headers: { 'Content-Type': 'application/json' },
    }),

  // Capability grants (TRA-1027 / ADR 0002). Superadmin-only, like the pair
  // above. The write is a whole-set replace and takes effect on the org's next
  // request — no restart, no token reissue.
  getOrgCapabilities: (orgId: number) =>
    apiClient.get<{ data: OrgCapabilitiesView }>(`/orgs/${orgId}/capabilities`),

  setOrgCapabilities: (orgId: number, body: SetOrgCapabilitiesRequest) =>
    apiClient.put<{ data: OrgCapabilitiesView }>(`/orgs/${orgId}/capabilities`, body, {
      headers: { 'Content-Type': 'application/json' },
    }),

  // Alerts waiting because a provider refused our own account. Superadmin-only:
  // a stopped alert is kept as failed and never sent. The stops send an empty
  // JSON body because axios drops Content-Type without one and the API needs it.
  listWaitingAlerts: () =>
    apiClient.get<{ data: WaitingAlertsOrg[] }>('/admin/waiting-alerts'),

  stopWaitingAlerts: (orgId: number) =>
    apiClient.post<{ data: StopWaitingAlertsResult }>(`/admin/orgs/${orgId}/waiting-alerts/stop`, {}, {
      headers: { 'Content-Type': 'application/json' },
    }),

  stopAllWaitingAlerts: () =>
    apiClient.post<{ data: StopWaitingAlertsResult }>('/admin/waiting-alerts/stop', {}, {
      headers: { 'Content-Type': 'application/json' },
    }),
};
