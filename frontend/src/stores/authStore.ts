import { create } from 'zustand';
import { persist } from 'zustand/middleware';
import { createStoreWithTracking } from './createStore';
import { authApi } from '@/lib/api/auth';
import { orgsApi } from '@/lib/api/orgs';
import type { User } from '@/lib/api/auth';
import type { UserProfile } from '@/types/org';
import { jwtDecode } from 'jwt-decode';
import * as Sentry from '@sentry/react';
import { authErrorMessage } from './authErrorMessage';
import { tellSessionExpired } from '@/lib/auth/sessionExpired';
import { newerStoredPair, tokenClaims, withRefreshLock } from '@/lib/auth/refreshLock';

interface AuthState {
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
  // Returns true on success. A refused token ends the session here.
  refresh: () => Promise<boolean>;
}

// The refresh exchange in flight, shared by concurrent refresh() calls.
let inFlightRefresh: Promise<boolean> | null = null;

// The session number goes up when a session starts on this device (login,
// signup) or ends (logout, a refused refresh token), and never on a token
// refresh or an org switch. Work begun for one session reads it again before
// acting, so a late answer cannot touch the session that replaced it.
let sessionNumber = 0;
export const currentSession = (): number => sessionNumber;

// Goes up whenever the session's tokens switch to another org. A request
// sent before a switch belongs to the old org and is never sent again.
let orgContextNumber = 0;
export const currentOrgContext = (): number => orgContextNumber;
export const orgContextChanged = (): void => {
  orgContextNumber++;
};

// The expired access token's claims, kept when initialize() drops it to
// resume the session: refresh() compares another tab's pair against them.
let resumedTokenClaims: ReturnType<typeof tokenClaims> = null;

// The session the server last refused a refresh token for. A request from it
// still tells the user the session expired; one from a session the user ended
// themselves does not.
let refusedSession: number | null = null;
export const wasRefused = (session: number | undefined): boolean =>
  session !== undefined && session === refusedSession;

export const useAuthStore = create<AuthState>()(
  persist(
    createStoreWithTracking(
      (set, get) => {
        // setOrgContext switches the session's current organization. It mints
        // a new access+refresh pair scoped to the selected org and updates
        // both store fields. Despite the historical name (refreshTokenWithOrg)
        // this is NOT the refresh-token flow — it is the org-switcher.
        const setOrgContext = async (orgId: number, actionName: string, attempt: number = 1): Promise<void> => {
          const session = sessionNumber;
          try {
            console.log('[AuthStore] Setting org context org_id:', orgId, attempt > 1 ? `(attempt ${attempt})` : '');
            const orgResponse = await orgsApi.setCurrentOrg({ org_id: orgId });
            // The session ended or was replaced while the exchange was out:
            // its tokens must not come back.
            if (sessionNumber !== session) return;
            orgContextNumber++;
            set({
              token: orgResponse.data.access_token,
              refreshToken: orgResponse.data.refresh_token,
            });

            // INVALIDATE: After setCurrentOrg() returns with org_id token.
            // 'auth-change': this runs only from Login and Signup, where there
            // is no previous org whose data could follow the user across. The
            // strict form deleted the anonymous scan the login was about to
            // enrich (TRA-1191).
            const { invalidateAllOrgScopedData } = await import('@/lib/cache/orgScopedCache');
            const { queryClient } = await import('@/lib/queryClient');
            await invalidateAllOrgScopedData(queryClient, 'auth-change');
          } catch (err) {
            if (sessionNumber !== session) return;
            if (attempt < 2) {
              console.warn('[AuthStore] setCurrentOrg failed, retrying...', err);
              await setOrgContext(orgId, actionName, attempt + 1);
            } else {
              console.error('[AuthStore] Failed to set org context after retry:', err);
              throw new Error(`${actionName} failed: could not set organization context`);
            }
          }
        };

        // endSessionOnDevice forgets the session here: both tokens, the user,
        // and all org-scoped data, keeping only the bare scan. It does not ask
        // the server to revoke anything; logout() does that after it.
        const endSessionOnDevice = () => {
          sessionNumber++;
          Sentry.setUser(null);
          set({
            user: null,
            token: null,
            refreshToken: null,
            isAuthenticated: false,
            isResumingSession: false,
            error: null,
            profile: null,
          });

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
          Promise.all([
            import('@/lib/cache/orgScopedCache'),
            import('@/lib/queryClient'),
          ]).then(([{ invalidateAllOrgScopedData }, { queryClient }]) => {
            invalidateAllOrgScopedData(queryClient, 'auth-change');
          });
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

        // Login action
        login: async (email: string, password: string) => {
          set({ isLoading: true, error: null });
          try {
            const response = await authApi.login({ email, password });
            const { access_token, refresh_token, user } = response.data.data;

            sessionNumber++;
            set({
              token: access_token,
              refreshToken: refresh_token,
              user,
              isAuthenticated: true,
              isResumingSession: false, // this session replaces any resume still out
              isLoading: false,
              error: null,
              // A resume of the previous session may have loaded its profile
              // meanwhile: it must not stand in for this user's.
              profile: null,
            });

            // Set Sentry user context
            Sentry.setUser({ id: String(user.id) });

            // Fetch profile to populate org data after login
            const session = sessionNumber;
            await get().fetchProfile();
            if (sessionNumber !== session) return;

            // Ensure token has org_id claim for org-scoped API calls
            const profile = get().profile;
            if (profile?.current_org?.id) {
              await setOrgContext(profile.current_org.id, 'Login');
            }
          } catch (err: unknown) {
            set({ error: authErrorMessage(err, 'Login failed'), isLoading: false });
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
            const { access_token, refresh_token, user } = response.data.data;

            sessionNumber++;
            set({
              token: access_token,
              refreshToken: refresh_token,
              user,
              isAuthenticated: true,
              isResumingSession: false, // this session replaces any resume still out
              isLoading: false,
              error: null,
              // A resume of the previous session may have loaded its profile
              // meanwhile: it must not stand in for this user's.
              profile: null,
            });

            // Set Sentry user context
            Sentry.setUser({ id: String(user.id) });

            // Fetch profile to populate org data after signup
            const session = sessionNumber;
            await get().fetchProfile();
            if (sessionNumber !== session) return;

            // Ensure token has org_id claim for org-scoped API calls
            const profile = get().profile;
            if (profile?.current_org?.id) {
              await setOrgContext(profile.current_org.id, 'Signup');
            }
          } catch (err: unknown) {
            set({ error: authErrorMessage(err, 'Signup failed'), isLoading: false });
            throw err;
          }
        },

        logout: async () => {
          // Forget the session on this device first. A login made while the
          // server is still answering is a new session, and the answer must
          // not end it.
          const refreshToken = get().refreshToken;
          endSessionOnDevice();

          // Best-effort server-side revoke of the old refresh token, so it
          // can't be exchanged again. Failures are ignored — the user wanted
          // out, and the access token expires shortly anyway. The endpoint
          // takes the token in the body and needs no access token.
          if (refreshToken) {
            try {
              await authApi.logout(refreshToken);
            } catch (err) {
              console.warn('[AuthStore] Server-side logout failed (ignored):', err);
            }
          }
        },

        // refresh exchanges the persisted refresh token for a new
        // access+refresh pair. Returns false if no refresh token is held or
        // the exchange fails. When the server refuses the token (401) the
        // session is over and is forgotten here, whoever called: the 401
        // interceptor, initialize(), or a live feed reconnecting. A failure
        // with no answer (offline, timeout) keeps the tokens.
        //
        // Concurrent calls share one exchange, and tabs take turns under a
        // shared lock. The server rotates the refresh token on every use and
        // treats a second use as a replay, revoking the whole session, so the
        // refresh initialize() starts on page load, one the 401 interceptor
        // starts for an early request, and one in another tab must not race.
        refresh: () => {
          if (inFlightRefresh) return inFlightRefresh;
          const currentRefresh = get().refreshToken;
          if (!currentRefresh) {
            return Promise.resolve(false);
          }
          const session = sessionNumber;
          // A login, signup or logout since the exchange went out replaced the
          // session, and so did an org switch (it rotates the refresh token):
          // the answer belongs to the old one.
          const replaced = () => sessionNumber !== session || get().refreshToken !== currentRefresh;
          const takeTokens = (token: string, refreshToken: string) => {
            const wasSignedOut = !get().isAuthenticated;
            set({ token, refreshToken });
            // The start with no answer left the user shown as signed out;
            // whichever refresh works next brings them back.
            const { user } = get();
            if (wasSignedOut && user) {
              set({ isAuthenticated: true });
              Sentry.setUser({ id: String(user.id) });
              void get().fetchProfile();
            }
          };
          const exchange = async (): Promise<boolean> => {
            // Replaced while it waited for the lock: the old token is not
            // this session's to send.
            if (replaced()) return !!get().token;
            try {
              // Another tab used this refresh token already: take the pair it
              // got instead of sending the used one again.
              const resuming = get().isResumingSession;
              const ours = tokenClaims(get().token) ?? (resuming ? resumedTokenClaims : null);
              const stored = newerStoredPair(currentRefresh, ours, get().user?.id, resuming);
              if (stored) {
                if (replaced()) return !!get().token;
                takeTokens(stored.token, stored.refreshToken);
                return true;
              }
              const response = await authApi.refresh(currentRefresh);
              if (replaced()) {
                return !!get().token;
              }
              takeTokens(response.data.access_token, response.data.refresh_token);
              return true;
            } catch (err) {
              console.warn('[AuthStore] Refresh failed:', err);
              // Same for a failure: it says nothing about a session that
              // replaced this one while the exchange was out.
              if (replaced()) {
                return !!get().token;
              }
              if ((err as { response?: { status?: number } })?.response?.status === 401) {
                const wasSignedIn = get().isAuthenticated;
                refusedSession = session;
                endSessionOnDevice();
                // Whoever called, a live feed included: someone shown as
                // signed in is told, and sent to log in.
                if (wasSignedIn) tellSessionExpired();
              }
              return false;
            }
          };
          // Cleared once settled. Not inside exchange(): with no lock it can
          // finish before this assignment, and the stale promise would stay.
          inFlightRefresh = withRefreshLock(exchange).finally(() => {
            inFlightRefresh = null;
          });
          return inFlightRefresh;
        },

        clearError: () => set({ error: null }),

        initialize: () => {
          // A second call while the startup refresh is out (React's StrictMode
          // runs mount effects twice) would find no token and drop the user.
          if (inFlightRefresh) return;
          const state = get();

          // Try the session once before showing anything as the user. The
          // expired token goes now, which also strips the names stored with
          // the scan while the refresh is pending.
          const resumeWithRefreshToken = () => {
            // An earlier build stored the refresh token with no user. There is
            // no one to show as signed in, so end that session instead.
            if (!get().user) {
              void get().logout();
              return;
            }
            const session = sessionNumber;
            resumedTokenClaims = tokenClaims(get().token);
            // Another tab (a browser restoring tabs together) may have used
            // the refresh token since this one loaded. This write goes to the
            // shared store: take the newer one rather than write the old back.
            const stored = newerStoredPair(get().refreshToken ?? '', resumedTokenClaims, get().user?.id, true);
            // Later pairs are measured against the one taken, not the expired one.
            if (stored) resumedTokenClaims = tokenClaims(stored.token);
            set({
              token: null,
              ...(stored && { refreshToken: stored.refreshToken }),
              isAuthenticated: false,
              isResumingSession: true,
            });
            void get().refresh().then((refreshed) => {
              set({ isResumingSession: false });
              // A login or logout since, or a refusal refresh() already acted
              // on: whatever session there is now is not this one's to change.
              if (sessionNumber !== session) return;
              // No answer from the server (offline, timeout): stay signed out
              // on screen but keep the refresh token, so the next load or the
              // next 401 tries it again. A refusal never gets here: refresh()
              // ended that session, which changed the number.
              // On success refresh() has already shown the user as logged in.
              if (!refreshed) return;
            });
          };

          if (!state.token) {
            // Only the refresh token is stored when the page was reloaded
            // while the startup refresh was still out.
            if (state.refreshToken) {
              console.warn('AuthStore: No access token, trying the refresh token');
              resumeWithRefreshToken();
              return;
            }
            set({ isAuthenticated: false, user: null });
            return;
          }

          try {
            const decoded = jwtDecode<{ exp: number }>(state.token);

            const now = Math.floor(Date.now() / 1000);
            if (decoded.exp && decoded.exp < now) {
              if (state.refreshToken) {
                console.warn('AuthStore: Token expired, trying the refresh token');
                resumeWithRefreshToken();
                return;
              }
              console.warn('AuthStore: Token expired, clearing auth state');
              endSessionOnDevice();
              return;
            }

            set({ isAuthenticated: true });

            // Restore Sentry user context from persisted state
            if (state.user) {
              Sentry.setUser({ id: String(state.user.id) });
            }
          } catch (error) {
            // An unreadable access token is no more use than an expired one.
            if (state.refreshToken) {
              console.warn('AuthStore: Failed to decode JWT, trying the refresh token:', error);
              resumeWithRefreshToken();
              return;
            }
            console.error('AuthStore: Failed to decode JWT, clearing auth state:', error);
            endSessionOnDevice();
          }
        },

        fetchProfile: async () => {
          const state = get();
          if (!state.isAuthenticated || !state.token) {
            return;
          }

          set({ profileLoading: true });
          const session = sessionNumber;
          try {
            const response = await orgsApi.getProfile();
            // Another session's profile by now: it must not show as theirs.
            if (sessionNumber !== session) return;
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
      name: 'auth-storage',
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
