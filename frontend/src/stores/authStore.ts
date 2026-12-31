import { create } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';
import { createStoreWithTracking } from './createStore';
import { initializeSession } from './authInitialize';
import { authApi } from '@/lib/api/auth';
import { orgsApi } from '@/lib/api/orgs';
import { AUTH_STORAGE_KEY, inThisTabOnly, sharedStorage, takeOtherTabsChange } from '@/lib/auth/sharedStorage';
import { isExpired, orgIdOf, sameUserAndOrg } from '@/lib/auth/tokenOrg';
import { queueTokenWork, withTabLock } from '@/lib/auth/tokenQueue';
import type { OrgInvalidationReason } from '@/lib/cache/orgScopedCache';
import type { AuthResponse, User } from '@/lib/api/auth';
import type { UserProfile } from '@/types/org';
import * as Sentry from '@sentry/react';

export interface AuthState {
  // State
  user: User | null;
  // token is the short-lived access JWT (the Bearer credential). Field name
  // kept as `token` to avoid churning every consumer that reads state.token.
  token: string | null;
  // refreshToken is the long-lived opaque secret exchanged at /auth/refresh.
  // Persisted alongside the access token; rotated on every successful refresh.
  refreshToken: string | null;
  isAuthenticated: boolean;
  // True while initialize() is trying the stored refresh token: whether the
  // user is logged in is not known yet.
  isResumingSession: boolean;
  isLoading: boolean;
  error: string | null;
  profile: UserProfile | null;
  profileLoading: boolean;
  // Changes of user or org made in another tab. The page remounts, dropping open forms.
  takeovers: number;

  // Actions
  login: (email: string, password: string) => Promise<void>;
  signup: (
    email: string,
    password: string,
    orgName?: string,
    invitationToken?: string,
    contact?: { name: string; phone: string; website: string },
    acknowledgeNonProd?: boolean
  ) => Promise<void>;
  logout: () => Promise<void>;
  clearError: () => void;
  initialize: () => void;
  fetchProfile: () => Promise<void>;
  // refresh exchanges the persisted refresh_token for a new access+refresh
  // pair. The 401 response interceptor calls this when an access JWT expires.
  // Returns true on success; on failure the caller is responsible for logout.
  refresh: () => Promise<boolean>;
}

// The refresh exchange in flight, shared by concurrent refresh() calls. A refresh
// token works once: a second exchange of it would revoke the whole session.
let inFlightRefresh: Promise<boolean> | null = null;
export const refreshInFlight = (): Promise<boolean> | null => inFlightRefresh;

const SIGNED_OUT = {
  user: null,
  token: null,
  refreshToken: null,
  isAuthenticated: false,
  isResumingSession: false,
  error: null,
  profile: null,
};

async function revoke(refreshToken: string): Promise<void> {
  try {
    await authApi.logout(refreshToken);
  } catch (err) {
    console.warn('[AuthStore] Server-side logout failed (ignored):', err);
  }
}

async function clearOrgData(reason: OrgInvalidationReason, thisTabOnly = false): Promise<void> {
  const [{ invalidateAllOrgScopedData }, { queryClient }] = await Promise.all([
    import('@/lib/cache/orgScopedCache'),
    import('@/lib/queryClient'),
  ]);
  await invalidateAllOrgScopedData(queryClient, reason, thisTabOnly);
}

export const useAuthStore = create<AuthState>()(
  persist(
    createStoreWithTracking(
      (set, get) => {
        // setOrgContext switches the session's current organization. It mints
        // a new access+refresh pair scoped to the selected org and updates
        // both store fields. Despite the historical name (refreshTokenWithOrg)
        // this is NOT the refresh-token flow — it is the org-switcher.
        const setOrgContext = async (orgId: number, actionName: string, attempt: number = 1): Promise<void> => {
          try {
            console.log('[AuthStore] Setting org context org_id:', orgId, attempt > 1 ? `(attempt ${attempt})` : '');
            if (!(await switchOrgTokens(orgId))) return;

            // INVALIDATE: After setCurrentOrg() returns with org_id token.
            // 'auth-change': this runs only from Login and Signup, where there
            // is no previous org whose data could follow the user across. The
            // strict form deleted the anonymous scan the login was about to
            // enrich (TRA-1191).
            await clearOrgData('auth-change');
          } catch (err) {
            if (attempt < 2) {
              console.warn('[AuthStore] setCurrentOrg failed, retrying...', err);
              await setOrgContext(orgId, actionName, attempt + 1);
            } else {
              console.error('[AuthStore] Failed to set org context after retry:', err);
              throw new Error(`${actionName} failed: could not set organization context`);
            }
          }
        };

        // Take the session a login or signup returned, in place of the one held here.
        const startSession = async ({ access_token, refresh_token, user }: AuthResponse['data']): Promise<void> => {
          const before = get();
          if (before.refreshToken) void revoke(before.refreshToken);
          set({
            token: access_token,
            refreshToken: refresh_token,
            user,
            profile: null,
            isAuthenticated: true,
            isResumingSession: false, // this session replaces any resume still out
            isLoading: false,
            error: null,
          });
          Sentry.setUser({ id: String(user.id) });

          // Another account's data must not stay on the page. A scan made while
          // signed out does: the login is about to look its tags up.
          // After an expired session it is not known whose data this is, so clear it too.
          if (before.user?.id !== user.id) {
            await clearOrgData(before.isAuthenticated ? 'org-switch' : 'auth-change');
          }
        };

        return {
        // Initial state
        user: null,
        token: null,
        refreshToken: null,
        isAuthenticated: false,
        isResumingSession: false,
        isLoading: false,
        error: null,
        profile: null,
        profileLoading: false,
        takeovers: 0,

        // Login action
        login: async (email: string, password: string) => {
          set({ isLoading: true, error: null });
          try {
            const response = await authApi.login({ email, password });
            await startSession(response.data.data);

            // Fetch profile to populate org data after login
            await get().fetchProfile();

            // Ensure token has org_id claim for org-scoped API calls
            const profile = get().profile;
            if (profile?.current_org?.id) {
              await setOrgContext(profile.current_org.id, 'Login');
            }
          } catch (err: unknown) {
            // Extract error message from RFC 7807 Problem Details format
            // Handle empty strings by checking truthy AND non-empty
            const axiosError = err as { response?: { data?: { error?: { detail?: string; title?: string } | string; detail?: string; title?: string } }; message?: string };
            const data = axiosError.response?.data;
            const errorObj = (typeof data?.error === 'object' ? data.error : data) as { detail?: string; title?: string } | undefined;
            let errorMessage =
              (typeof errorObj?.detail === 'string' && errorObj.detail.trim()) ||
              (typeof errorObj?.title === 'string' && errorObj.title.trim()) ||
              (typeof data?.error === 'string' && data.error.trim()) ||
              (typeof axiosError.message === 'string' && axiosError.message.trim()) ||
              'Login failed';

            // Ensure it's always a string (defensive coding)
            if (typeof errorMessage !== 'string') {
              errorMessage = JSON.stringify(errorMessage);
            }

            set({
              error: errorMessage,
              isLoading: false,
            });
            throw err;
          }
        },

        // Signup action
        signup: async (
          email: string,
          password: string,
          orgName?: string,
          invitationToken?: string,
          contact?: { name: string; phone: string; website: string },
          acknowledgeNonProd?: boolean
        ) => {
          set({ isLoading: true, error: null });
          try {
            const response = await authApi.signup({
              email,
              password,
              org_name: orgName,
              name: contact?.name,
              phone: contact?.phone,
              website: contact?.website,
              acknowledge_non_prod: acknowledgeNonProd,
              invitation_token: invitationToken,
            });
            await startSession(response.data.data);

            // Fetch profile to populate org data after signup
            await get().fetchProfile();

            // Ensure token has org_id claim for org-scoped API calls
            const profile = get().profile;
            if (profile?.current_org?.id) {
              await setOrgContext(profile.current_org.id, 'Signup');
            }
          } catch (err: unknown) {
            // Extract error message from RFC 7807 Problem Details format
            // Handle empty strings by checking truthy AND non-empty
            const axiosError = err as { response?: { data?: { error?: { detail?: string; title?: string } | string; detail?: string; title?: string } }; message?: string };
            const data = axiosError.response?.data;
            const errorObj = (typeof data?.error === 'object' ? data.error : data) as { detail?: string; title?: string } | undefined;
            let errorMessage =
              (typeof errorObj?.detail === 'string' && errorObj.detail.trim()) ||
              (typeof errorObj?.title === 'string' && errorObj.title.trim()) ||
              (typeof data?.error === 'string' && data.error.trim()) ||
              (typeof axiosError.message === 'string' && axiosError.message.trim()) ||
              'Signup failed';

            // Ensure it's always a string (defensive coding)
            if (typeof errorMessage !== 'string') {
              errorMessage = JSON.stringify(errorMessage);
            }

            set({
              error: errorMessage,
              isLoading: false,
            });
            throw err;
          }
        },

        logout: async () => {
          // Best-effort server-side revoke: if a refresh token is held, ask
          // the backend to mark it revoked so it can't be exchanged again.
          // Failures here don't block the client-side clear — the user wanted
          // out, and the access token expires shortly anyway.
          // Not awaited: a login made meanwhile must not be cleared by this one.
          syncSession();
          const { refreshToken } = get();

          // Clear Sentry user context
          Sentry.setUser(null);

          set(SIGNED_OUT);
          if (refreshToken) void revoke(refreshToken);

          // Clear all org-scoped data.
          //
          // 'auth-change': logging out leaves no org, so there is no other org's
          // data to keep the scan away from. tagStore's logout subscription has
          // always been written to strip enrichment and KEEP the bare scan —
          // the strict clear here ran on the same transition and silently
          // overrode it, so that handler had never once had an effect. Same
          // two-features-cancelling-out shape as the login defect (TRA-1191).
          //
          // Asset and location data is still stripped. Only the EPCs the
          // antenna actually saw survive, which is the state an anonymous scan
          // would have left anyway.
          void clearOrgData('auth-change');
        },

        // refresh exchanges the persisted refresh token for a new
        // access+refresh pair. Returns false if no refresh token is held or
        // the server rejects the exchange. The 401 interceptor uses this and
        // is responsible for triggering logout when refresh fails.
        refresh: () => {
          if (inFlightRefresh) return inFlightRefresh;
          syncSession();
          const { token: tokenBefore, refreshToken } = get();
          if (!refreshToken) {
            return Promise.resolve(false);
          }
          inFlightRefresh = withTabLock(async () => {
            try {
              // Another tab may have refreshed while this one waited.
              syncSession();
              const { token, refreshToken: currentRefresh } = get();
              if (token && token !== tokenBefore && !isExpired(token)) return true;
              if (!currentRefresh) return false;

              const response = await authApi.refresh(currentRefresh);

              // Signed out, or in again, meanwhile: the old session must not come back.
              syncSession();
              if (get().refreshToken !== currentRefresh) {
                await revoke(response.data.refresh_token);
                // Only a new access token counts: one taken with a refresh token alone is this tab's old one.
                const { token: now } = get();
                return !!now && now !== tokenBefore && !isExpired(now);
              }
              // A refresh token taken from another tab can be for another org.
              const newToken = response.data.access_token;
              const before = get();
              const changed = !!before.token && !sameUserAndOrg(before.token, newToken);
              set({ token: newToken, refreshToken: response.data.refresh_token });
              if (changed) {
                // In this tab only: the scan cleared for it may be another tab's newer one.
                inThisTabOnly(() => set({ takeovers: before.takeovers + 1, profile: null }));
                void clearOrgData('org-switch', true)
                  .catch((err) => console.error('[AuthStore] Failed to clear org data:', err))
                  .then(() => loadProfile(newToken));
              }
              // A page load that got no answer kept the session but showed the
              // user as signed out. It works again, so show them signed in.
              const { user, isAuthenticated } = get();
              if (user && !isAuthenticated) {
                set({ isAuthenticated: true });
                Sentry.setUser({ id: String(user.id) });
                void get().fetchProfile();
              }
              return true;
            } catch (err) {
              console.warn('[AuthStore] Refresh failed:', err);
              return false;
            }
            // Sending the token without the lock could spend it twice, which ends the
            // session. This counts as no answer from the server.
          }, async () => false).finally(() => {
            inFlightRefresh = null;
          });
          return inFlightRefresh;
        },

        clearError: () => set({ error: null }),

        initialize: () => {
          // A second call while the startup refresh is out (React's StrictMode
          // runs mount effects twice) would find no token and drop the user.
          if (inFlightRefresh) return;
          initializeSession(get, set, clearOrgData, syncSession);
        },

        fetchProfile: async () => {
          const state = get();
          if (!state.isAuthenticated || !state.token) {
            return;
          }

          set({ profileLoading: true });
          try {
            const response = await orgsApi.getProfile();
            set({
              profile: response.data.data,
              profileLoading: false,
            });
          } catch (error) {
            console.error('AuthStore: Failed to fetch profile:', error);
            set({ profileLoading: false });
          }
        },
      };
      },
      'authStore'
    ),
    {
      name: AUTH_STORAGE_KEY,
      storage: createJSONStorage(sharedStorage),
      partialize: (state) => ({
        token: state.token,
        refreshToken: state.refreshToken,
        user: state.user,
      }),
      onRehydrateStorage: () => (state) => {
        if (state) {
          if ((window as any).__OPENREPLAY__) {
            console.log('AuthStore: Sanitizing sensitive data for OpenReplay');
          }
        }
      },
    }
  )
);

// syncSession takes over a session change made in another tab. Returns true if the
// user or org is no longer the one this tab was showing.
export function syncSession(): boolean {
  const stored = takeOtherTabsChange();
  if (!stored) return false;
  const before = useAuthStore.getState();
  const { token, refreshToken } = stored;

  if (!token) {
    // A refresh token alone is a session whose access token ran out, not a logout.
    // It is the newest one, so the one held here may be spent: take it for this user.
    if (refreshToken) {
      const user = stored.user as User | null;
      const sameUser = !!user && !!before.user && user.id === before.user.id;
      if (before.refreshToken && refreshToken !== before.refreshToken && sameUser) {
        inThisTabOnly(() => useAuthStore.setState({ refreshToken, user }));
      }
      return false;
    }
    if (!before.token && !before.refreshToken) return false;
    // Counted, so a form left open here is gone if someone else signs in next.
    inThisTabOnly(() => useAuthStore.setState({ ...SIGNED_OUT, takeovers: before.takeovers + 1 }));
    Sentry.setUser(null);
    void clearOrgData('auth-change', true);
    return true;
  }

  const same = !!before.token && sameUserAndOrg(before.token, token);
  // Not started yet, or the unsubscribe page, which never starts a session.
  const idle = !!before.token && !before.isAuthenticated;
  const user = (stored.user as User | null) ?? (same ? before.user : null);
  inThisTabOnly(() =>
    useAuthStore.setState({
      token,
      refreshToken,
      user,
      isAuthenticated: !idle,
      // Signed in now, so nothing waits for a resume still out.
      ...(idle ? {} : { isResumingSession: false }),
      takeovers: before.takeovers + (before.token && !same ? 1 : 0),
      profile: same ? before.profile : null,
    })
  );
  // The other tab may have made the forced password change. Only the server knows:
  // the stored user is as old as the login.
  if (same && !idle && before.profile?.must_change_password) void useAuthStore.getState().fetchProfile();
  if (same || idle) return !same;

  if (user) Sentry.setUser({ id: String(user.id) });
  // Coming from no org, this is a login: keep the scan and look its tags up.
  const hadOrg = !!before.token && !!orgIdOf(before.token);
  void clearOrgData(hadOrg ? 'org-switch' : 'auth-change', true)
    .catch((err) => console.error('[AuthStore] Failed to clear org data:', err))
    .then(() => loadProfile(token));
  return true;
}

// Without a profile the tab shows no org or role, so this tries until it has one.
export async function loadProfile(forToken: string): Promise<void> {
  for (let delay = 2000; ; delay = Math.min(delay * 2, 30000)) {
    const { token, profile, fetchProfile } = useAuthStore.getState();
    if (profile || !token || !sameUserAndOrg(token, forToken)) return;
    await fetchProfile();
    if (useAuthStore.getState().profile) return;
    await new Promise((r) => setTimeout(r, delay));
  }
}

window.addEventListener('storage', (event) => {
  // The key is null when all of storage was cleared.
  if (event.key === null || event.key === AUTH_STORAGE_KEY) syncSession();
});

// switchOrgTokens gets tokens for another org and stores them. Returns false, and
// stores nothing, if the user logged out or another one logged in meanwhile:
// neither user's session may end up in the other's hands.
export async function switchOrgTokens(orgId: number): Promise<boolean> {
  const userBefore = useAuthStore.getState().user?.id;
  const sameSession = () => {
    const { token, user } = useAuthStore.getState();
    return !!token && user?.id === userBefore;
  };

  return queueTokenWork(async () => {
    syncSession();
    if (!sameSession()) return false;
    const { data } = await orgsApi.setCurrentOrg({ org_id: orgId });
    syncSession();
    if (!sameSession()) {
      await revoke(data.refresh_token);
      return false;
    }
    const { refreshToken: replaced } = useAuthStore.getState();
    useAuthStore.setState({ token: data.access_token, refreshToken: data.refresh_token });
    // The server leaves the old one working, and a later logout would miss it.
    if (replaced) void revoke(replaced);
    return true;
  });
}
