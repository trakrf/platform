import axios, { AxiosError, type InternalAxiosRequestConfig } from 'axios';
import { currentOrgContext, currentSession, useAuthStore, wasRefused } from '@/stores/authStore';
import { tellSessionExpired } from '@/lib/auth/sessionExpired';

const getApiUrl = (): string => {
  const apiUrl = import.meta.env.VITE_API_URL || '/api/v1';

  if (apiUrl && apiUrl !== '/api/v1') {
    try {
      new URL(apiUrl);
    } catch (err) {
      console.warn(`[API Client] Invalid VITE_API_URL format: ${apiUrl}. Falling back to /api/v1`);
      return '/api/v1';
    }
  }

  console.info('[API Client] Using API URL:', apiUrl);
  return apiUrl;
};

export const API_BASE_URL = getApiUrl();

export const apiClient = axios.create({
  baseURL: API_BASE_URL,
  headers: {
    'Content-Type': 'application/json',
  },
});

// Request interceptor: Inject Bearer token from localStorage
apiClient.interceptors.request.use((config) => {
  const authStorage = localStorage.getItem('auth-storage');

  if (authStorage) {
    try {
      const { state } = JSON.parse(authStorage);
      if (state?.token) {
        config.headers.Authorization = `Bearer ${state.token}`;
      }
    } catch (err) {
      console.error('Failed to parse auth storage:', err);
    }
  }

  // Which session sent it: a 401 answered after a new login must not end it.
  (config as RetriableConfig)._session = currentSession();
  (config as RetriableConfig)._org = currentOrgContext();
  return config;
});

// Response interceptor: on a 401 from anything except /auth/refresh itself,
// try to refresh the access token once and replay the original request. If
// the server refuses the refresh token (revoked, expired, replay-detected),
// refresh() ends the session and tells the user. If the refresh gets no
// answer, only the request fails.
//
// Concurrency dedupe: a page mount typically fans out several GETs in
// parallel. When the access token has just expired, all of them 401 at the
// same time. We dedupe to a single in-flight refresh via `inFlightRefresh`;
// concurrent failures await the same promise instead of each minting a new
// refresh and racing to clobber the store. Without dedupe, single-use
// rotation on the server would treat all-but-one of those concurrent
// refreshes as a replay attack and revoke the whole chain.

// _retry is a per-request marker — once a request has been replayed after a
// successful refresh, a subsequent 401 must NOT trigger another refresh.
// Otherwise a backend that returns 401 for a legitimately-forbidden access
// would loop forever.
interface RetriableConfig extends InternalAxiosRequestConfig {
  _retry?: boolean;
  _session?: number;
  _org?: number;
}

let inFlightRefresh: Promise<boolean> | null = null;

const performRefresh = (): Promise<boolean> => {
  if (inFlightRefresh) return inFlightRefresh;
  inFlightRefresh = useAuthStore
    .getState()
    .refresh()
    .finally(() => {
      inFlightRefresh = null;
    });
  return inFlightRefresh;
};

// A 401 from these is the answer itself (a bad refresh token, wrong
// credentials), not an expired access token: never refresh and retry for
// them. Retrying a wrong password would bring back a stored session.
const AUTH_ENDPOINTS = ['/auth/refresh', '/auth/logout', '/auth/login', '/auth/signup', '/auth/forgot-password', '/auth/reset-password'];
const isAuthMaintenanceRequest = (url: string | undefined): boolean => {
  if (!url) return false;
  return AUTH_ENDPOINTS.some((endpoint) => url.endsWith(endpoint));
};

// For a 401 with no refresh to try: no refresh token held, or the request
// failed again after one. sentInSession is the session it went out in.
const forceLogoutAndRedirect = (wasSignedIn: boolean, sentInSession: number | undefined) => {
  const { token, refreshToken } = useAuthStore.getState();
  const stored = !!(token || refreshToken);
  // Tokens from a login since this request went out: the 401 is about a
  // session that is over, and the new one is not this request's to end.
  if (stored && sentInSession !== currentSession()) return;
  // The session ended since, and not because the server refused it: the
  // user logged out themselves, so there is nothing to tell them.
  if (sentInSession !== currentSession() && !wasRefused(sentInSession)) return;
  // logout() is async (it calls /auth/logout server-side) but we don't await
  // — the user seeing the toast/redirect immediately matters more than the
  // server-side revoke completing here. logout() handles its own errors.
  if (stored) void useAuthStore.getState().logout();
  // When the screen already showed the user as signed out, for example a page
  // load with an expired access token, there is no session to tell them about
  // and no reason to move them off the screen they are on.
  if (!wasSignedIn) return;
  tellSessionExpired();
};

apiClient.interceptors.response.use(
  (response) => response,
  async (error: AxiosError) => {
    const status = error.response?.status;
    const original = error.config as RetriableConfig | undefined;

    if (status !== 401 || !original) {
      return Promise.reject(error);
    }

    // A 401 from /auth/refresh itself means the refresh token is bad —
    // chain compromised, revoked, or expired. No retry, and no logout here:
    // the caller of refresh() acts on its result, which also knows whether a
    // new login replaced the session while the exchange was out. Logging out
    // here would revoke that new session. Same for /auth/logout: don't loop
    // logout calls.
    if (isAuthMaintenanceRequest(original.url)) {
      return Promise.reject(error);
    }

    // A request from a session that has since ended or been replaced: no
    // refresh, no retry and nothing to end. Retrying would send it again with
    // whoever is logged in now, or in the org switched to since.
    if (original._session !== currentSession() || original._org !== currentOrgContext()) {
      return Promise.reject(error);
    }

    const wasSignedIn = useAuthStore.getState().isAuthenticated;

    // Avoid infinite retry loops if the replayed request 401s again.
    if (original._retry) {
      forceLogoutAndRedirect(wasSignedIn, original._session);
      return Promise.reject(error);
    }

    // No refresh token held (e.g., very first login flow with a stale
    // access token in localStorage from before this feature) — original
    // forced-logout behavior is correct.
    if (!useAuthStore.getState().refreshToken) {
      forceLogoutAndRedirect(wasSignedIn, original._session);
      return Promise.reject(error);
    }

    // A refused refresh token has already ended the session, and told the
    // user, inside refresh(). Any other failure (no answer, the timeout) says
    // nothing about the session: only this request is refused.
    const refreshed = await performRefresh();
    if (!refreshed) {
      return Promise.reject(error);
    }

    // A login, logout or org switch while the refresh was out: same as
    // above, and a request for one org is never sent again in another.
    if (original._session !== currentSession() || original._org !== currentOrgContext()) {
      return Promise.reject(error);
    }

    // Replay the original request. The request interceptor will read the
    // new access token from the store on its way out.
    original._retry = true;
    return apiClient(original);
  }
);
