/**
 * Organization RBAC Types
 * Types for organization management, roles, and membership
 */

// Role hierarchy: owner > admin > manager > operator > viewer
export type OrgRole = 'owner' | 'admin' | 'manager' | 'operator' | 'viewer';

/**
 * Minimal org reference (for lists)
 */
export interface UserOrg {
  id: number;
  name: string;
}

/**
 * Org with user's role (for current org context)
 */
export interface UserOrgWithRole {
  id: number;
  name: string;
  /** Globally-unique URL-safe slug; used to pre-fill the {org_slug}/ publish_topic prefix (TRA-922). */
  identifier: string;
  role: OrgRole;
  /** TRA-947 entitlement: computed server-side; single source of truth for paid access. */
  is_entitled: boolean;
  /** Raw subscription flag, surfaced for display. */
  subscription_enabled: boolean;
  /** RFC3339; surfaced for renew/countdown copy. Absent when never subscribed. */
  subscription_expires_at?: string | null;
  /**
   * TRA-1025 / ADR 0002: the org's granted capability names, sorted. Computed
   * server-side and always serialized (`[]`, never null) — zero grants is the
   * default for every org. Read via `useCapability`, never gated on directly.
   */
  capabilities: string[];
}

/**
 * User profile with org memberships
 * Returned by GET /api/v1/users/me
 */
export interface UserProfile {
  id: number;
  name: string;
  email: string;
  is_superadmin: boolean;
  /**
   * TRA-1135: the account was provisioned with a bootstrap password and is
   * held behind the change-password screen until the user sets their own.
   * Re-derived from the server on every load, unlike the copy on the
   * persisted login user.
   */
  must_change_password: boolean;
  current_org: UserOrgWithRole | null;
  orgs: UserOrg[];
}

/**
 * Full organization entity
 */
export interface Organization {
  id: number;
  name: string;
  identifier: string;
  is_active: boolean;
  created_at: string;
  updated_at: string;
  /** TRA-947 manual entitlement kill switch. */
  subscription_enabled: boolean;
  /** RFC3339; null/absent = never expires. */
  subscription_expires_at?: string | null;
}

/**
 * A row in the superadmin all-orgs list (TRA-949). Mirrors the backend
 * organization.AdminOrgListItem.
 */
/** Alerts in one org waiting because a provider refused our own account (superadmin). */
export interface WaitingAlertsOrg {
  org_id: number;
  org_name: string;
  count: number;
  /** When the oldest of them was created (ISO 8601). */
  oldest_waiting_since: string;
}

export interface StopWaitingAlertsResult {
  stopped: number;
}

export interface AdminOrgListItem {
  id: number;
  name: string;
  identifier: string;
  subscription_enabled: boolean;
  subscription_expires_at?: string | null;
  /** Canonical backend entitlement, including the configured grace window. */
  is_entitled: boolean;
  /** Registered fixed (MQTT) readers; for a cut-off org these publish but nothing is recorded. */
  fixed_reader_count?: number;
  member_count: number;
  /**
   * TRA-1027: the org's granted capability names, sorted. Always sent (`[]`,
   * never null) — zero grants is the default and the norm.
   */
  capabilities: string[];
}

/**
 * GET/PUT /orgs/{id}/capabilities payload (TRA-1027).
 *
 * `available` is the backend's capability vocabulary, shipped with every
 * response so the grant UI renders its checkboxes from server truth. Do not
 * replace it with a frontend list: a capability the backend knows and the
 * frontend does not would be ungrantable, and would look identical to a
 * capability nobody has granted.
 */
export interface OrgCapabilitiesView {
  capabilities: string[];
  available: string[];
}

/**
 * Superadmin capability grant payload (TRA-1027). Whole-set replace: names in
 * the list are granted, names left out are revoked. An empty list revokes
 * everything; omitting the field entirely is a 400, not a silent revoke.
 */
export interface SetOrgCapabilitiesRequest {
  capabilities: string[];
}

/**
 * Superadmin entitlement edit payload (TRA-949). subscription_expires_at null
 * clears the expiry (never expires).
 */
export interface UpdateEntitlementRequest {
  subscription_enabled: boolean;
  subscription_expires_at: string | null;
}

/**
 * Request to create a new organization
 */
export interface CreateOrgRequest {
  name: string;
}

/**
 * Response from creating an organization
 */
export interface CreateOrgResponse {
  data: Organization;
}

/**
 * Request to set the current organization
 */
export interface SetCurrentOrgRequest {
  org_id: number;
}

/**
 * Organization member (for Phase 3b: Members screen)
 */
export interface OrgMember {
  user_id: number;
  name: string;
  email: string;
  role: OrgRole;
  joined_at: string;
}

/**
 * Invitation (for Phase 3c: Invitations)
 */
export interface Invitation {
  id: number;
  email: string;
  role: OrgRole;
  invited_by: { id: number; name: string } | null;
  expires_at: string;
  created_at: string;
}

/**
 * Response from accepting an invitation
 */
export interface AcceptInvitationResponse {
  message: string;
  org_id: number;
  org_name: string;
  role: string;
}

/**
 * Org-tier geofence tuning overrides (TRA-955). A null/absent field means
 * "unset" — the engine falls back to the system/code default. Precedence is
 * per-output override > org default > system default.
 */
export interface GeofenceDefaults {
  rssi_threshold?: number | null;
  age_out_seconds?: number | null;
  auto_off_seconds?: number | null;
  mode?: 'egress' | 'presence' | null;
}

/**
 * Fully-resolved system/code-tier tuning, returned alongside the org overrides
 * so the UI can show system values as placeholders.
 */
export interface GeofenceTuning {
  rssi_threshold: number;
  age_out_seconds: number;
  auto_off_seconds: number;
  mode: 'egress' | 'presence';
}

/**
 * GET/PATCH /orgs/{id}/geofence-defaults payload.
 */
export interface GeofenceDefaultsView {
  defaults: GeofenceDefaults;
  system_defaults: GeofenceTuning;
}
