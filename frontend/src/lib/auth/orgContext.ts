/**
 * Shared org-context utilities for verifying and refreshing
 * the JWT's current_org_id claim.
 *
 * Used by any code that needs to ensure the token has valid
 * org context before making org-scoped API calls.
 */
import { switchOrgTokens, syncSession, useAuthStore } from '@/stores/authStore';
import { orgIdOf, SESSION_CHANGED } from '@/lib/auth/tokenOrg';
import { queryClient } from '@/lib/queryClient';

/**
 * Extract current_org_id from the JWT in localStorage.
 * Returns null if missing, zero, or token is invalid.
 */
export function getTokenOrgId(): number | null {
  try {
    const authStorage = localStorage.getItem('auth-storage');
    if (!authStorage) return null;

    const { state } = JSON.parse(authStorage);
    if (!state?.token) return null;

    return orgIdOf(state.token);
  } catch {
    return null;
  }
}

/**
 * Call setCurrentOrg for the given org and persist the returned token pair.
 *
 * Zustand persist middleware wraps setState, so the tokens persist to localStorage.
 */
export async function setOrgToken(orgId: number): Promise<void> {
  if (!(await switchOrgTokens(orgId))) {
    throw new Error('The session ended before the organization switch completed.');
  }
}

/**
 * Refresh the JWT with the current org context.
 *
 * Fetches the user profile if not loaded, then calls setCurrentOrg
 * to get a new token with the org_id claim.
 *
 * Returns true if the token was successfully refreshed.
 */
export async function refreshOrgToken(): Promise<boolean> {
  try {
    const profile = useAuthStore.getState().profile;
    if (!profile) {
      await useAuthStore.getState().fetchProfile();
    }
    const currentOrgId = useAuthStore.getState().profile?.current_org?.id;
    if (!currentOrgId) return false;

    await setOrgToken(currentOrgId);
    return true;
  } catch {
    return false;
  }
}

/**
 * Ensure the JWT has a valid current_org_id claim AND that it matches the
 * profile's current_org. Refreshes the token to realign when either:
 *   - the claim is missing entirely, or
 *   - the claim disagrees with the profile (TRA-812 — JWT/profile drift).
 *
 * Drift can arise when the persisted token survives a backend change to the
 * caller's last_org_id (server-side current-org rotation,
 * cache eviction order, etc.). Without realigning here the scan/lookup path
 * and the save path silently key off different orgs and the backend rejects
 * the save with "not found or access denied".
 *
 * Throws if org context cannot be established.
 */
export async function ensureOrgContext(): Promise<number> {
  // Taking the other tab's org here would save this tab's form to the wrong org.
  if (syncSession()) {
    throw new Error(SESSION_CHANGED);
  }
  const tokenOrgId = getTokenOrgId();
  const profileOrgId = useAuthStore.getState().profile?.current_org?.id ?? null;

  // Happy path: token org matches the profile (or the profile hasn't been
  // loaded yet, in which case the token is the only source of truth).
  if (tokenOrgId && (profileOrgId === null || tokenOrgId === profileOrgId)) {
    return tokenOrgId;
  }

  if (tokenOrgId && profileOrgId && tokenOrgId !== profileOrgId) {
    console.warn('[OrgContext] JWT/profile drift detected, refreshing token', {
      tokenOrgId, profileOrgId,
    });
  } else {
    console.warn('[OrgContext] JWT missing org_id claim, refreshing token');
  }

  const refreshed = await refreshOrgToken();
  if (!refreshed) {
    throw new Error('No organization context. Please select an organization and try again.');
  }

  const newOrgId = getTokenOrgId();
  if (!newOrgId) {
    throw new Error('No organization context. Please select an organization and try again.');
  }
  // Lists already asked for came, or will be refused, under the old token. Reset,
  // because invalidating does not restart a request that has no data yet.
  void queryClient.resetQueries();
  return newOrgId;
}
