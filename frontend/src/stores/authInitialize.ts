import { jwtDecode } from 'jwt-decode';
import * as Sentry from '@sentry/react';
import { inThisTabOnly } from '@/lib/auth/sharedStorage';
import { isExpired, sameUserAndOrg } from '@/lib/auth/tokenOrg';
import type { OrgInvalidationReason } from '@/lib/cache/orgScopedCache';
import type { AuthState } from './authStore';

/**
 * What a page load makes of the stored session. A usable access token shows
 * the user as signed in. An expired or unreadable one with a refresh token
 * tries that once; until it answers, the user is shown as signed out and the
 * scan list shows no names. With no refresh token the session is over.
 */
export function initializeSession(
  get: () => AuthState,
  set: (partial: Partial<AuthState>) => void,
  clearOrgData: (reason: OrgInvalidationReason, thisTabOnly?: boolean) => Promise<void>,
  syncSession: () => boolean
): void {
  const state = get();

  // Try the session once before showing anything as the user. The
  // expired token goes now, which also strips the names stored with
  // the scan while the refresh is pending.
  const resumeWithRefreshToken = () => {
    // Another tab may have stored a newer pair, or another login, since this
    // one loaded. Take it first, so the write below never puts a spent
    // refresh token back over it.
    const changed = syncSession();
    const { token, user, refreshToken, isAuthenticated } = get();
    // Another tab signed out meanwhile, or signed this one in (it loaded with
    // no access token): this tab has followed it.
    if (!refreshToken || isAuthenticated) return;
    // Another user or org: what this tab loaded for the old one goes.
    const sameSession = !!token && !!state.token && sameUserAndOrg(token, state.token);
    if (changed && !sameSession) void clearOrgData('org-switch', true);
    // Another tab got a new pair for this user and org meanwhile: use it,
    // rather than drop it and spend its refresh token again.
    if (sameSession && token !== state.token && !isExpired(token!) && user) {
      set({ isAuthenticated: true });
      Sentry.setUser({ id: String(user.id) });
      void get().fetchProfile();
      return;
    }
    // An earlier build stored the refresh token with no user. There is
    // no one to show as signed in, so end that session instead.
    if (!user) {
      void get().logout();
      return;
    }
    // Stored too, so a signed-out load later shows no names either.
    set({ token: null, isAuthenticated: false, isResumingSession: true });
    void get().refresh().then((refreshed) => {
      set({ isResumingSession: false });
      // A refused refresh token has logged out already, in the API client.
      // No answer (offline, timeout) keeps the refresh token for the next
      // load. A login meanwhile, here or in another tab, already shows
      // whoever it is.
      const { token, user, isAuthenticated } = get();
      if (!refreshed || !token || !user || isAuthenticated) return;
      set({ isAuthenticated: true });
      Sentry.setUser({ id: String(user.id) });
      void get().fetchProfile();
    });
  };

  if (!state.token) {
    // A refresh token with no access token: try it too.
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
      // Another open tab may still be signed in and about to refresh.
      inThisTabOnly(() => set({
        token: null,
        user: null,
        isAuthenticated: false,
      }));
      void clearOrgData('auth-change', true);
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
    set({
      token: null,
      user: null,
      isAuthenticated: false,
    });
    void clearOrgData('auth-change', true);
  }
}
