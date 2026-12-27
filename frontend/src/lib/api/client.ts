import axios, { AxiosError, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios';
import { tellSentBeforeChange } from '@/lib/auth/sentBeforeChange';
import { tellSessionExpired } from '@/lib/auth/sessionExpired';
import { sameUserAndOrg, SENT_BEFORE_CHANGE, SESSION_CHANGED } from '@/lib/auth/tokenOrg';
import { queueTokenWork } from '@/lib/auth/tokenQueue';
import { refreshInFlight, syncSession, useAuthStore } from '@/stores/authStore';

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

// Login and the like work without a session. The rest act for the user and org on screen.
const needsNoSession = (url = ''): boolean =>
  url.startsWith('/auth/') && !url.startsWith('/auth/password') && !url.startsWith('/auth/accept-invite');

// Request interceptor: Inject Bearer token
apiClient.interceptors.request.use((config) => {
  // Another tab may have just changed the session. What this tab was about to
  // send was meant for the user and org it was showing until now.
  const wasSignedIn = !!useAuthStore.getState().token;
  if (syncSession() && wasSignedIn && !needsNoSession(config.url)) {
    throw new Error(SESSION_CHANGED);
  }

  const { token } = useAuthStore.getState();
  if (token) config.headers.Authorization = `Bearer ${token}`;
  return config;
});

// Response interceptor: on a 401 from anything except /auth/refresh itself,
// try to refresh the access token once and replay the original request. If
// the refresh fails (no refresh token held, revoked, expired, replay-detected,
// etc.) fall back to the legacy behavior: clear auth state, toast, redirect.
//
// Concurrency dedupe: a page mount typically fans out several GETs in
// parallel. When the access token has just expired, all of them 401 at the
// same time. The store's refresh() dedupes them to a single exchange;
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
}

const isAuthMaintenanceRequest = (url: string | undefined): boolean => {
  if (!url) return false;
  return url.endsWith('/auth/refresh') || url.endsWith('/auth/logout');
};

const forceLogoutAndRedirect = () => {
  // logout() is async (it calls /auth/logout server-side) but we don't await
  // — the user seeing the toast/redirect immediately matters more than the
  // server-side revoke completing here. logout() handles its own errors.
  const { isAuthenticated, logout } = useAuthStore.getState();
  void logout();
  // Someone shown as signed out has no session to be told about, and stays put.
  if (isAuthenticated) tellSessionExpired();
};

const sentToken = (config: RetriableConfig): string =>
  String(config.headers.Authorization ?? '').replace(/^Bearer /, '');

// Send a request again with the token now in the store. A request made by one
// user or for one org is never sent again as another: a create would land under
// the wrong user or in the wrong org.
const sameSession = (original: RetriableConfig): boolean => {
  const sent = sentToken(original);
  return !sent || sameUserAndOrg(sent, useAuthStore.getState().token ?? '');
};

const replay = (original: RetriableConfig, error: AxiosError) => {
  if (!sameSession(original)) return Promise.reject(error);
  original._retry = true;
  return apiClient(original);
};

// These answers carry new tokens. Their callers check the session themselves, and
// must see the tokens to end a session nobody will use.
const bringsTokens = (url = ''): boolean =>
  needsNoSession(url) || url.startsWith('/auth/password') || url.startsWith('/users/me/current-org');

// A lookup is sent as a POST, to fit a long list of tags.
const isRead = ({ method, url = '' }: InternalAxiosRequestConfig): boolean =>
  method === 'get' || url.startsWith('/lookup/');

apiClient.interceptors.response.use(
  (response) => {
    // An answer for the previous user or org must not reach the page: it would show
    // or store their data, or carry on a save under the new one.
    if (!bringsTokens(response.config.url)) {
      syncSession();
      if (!sameSession(response.config)) {
        if (isRead(response.config)) throw new Error(SESSION_CHANGED);
        tellSentBeforeChange();
        throw new Error(SENT_BEFORE_CHANGE);
      }
    }
    return response;
  },
  (error: AxiosError) =>
    recover(error).catch((err: unknown) => {
      // A failed step also ends the rest of a save if another user or org took over.
      const { config } = error;
      if (err === error && config && !bringsTokens(config.url)) {
        syncSession();
        if (useAuthStore.getState().token && !sameSession(config)) throw new Error(SESSION_CHANGED);
      }
      throw err;
    })
);

// Sends a request again if it only failed because its access token had run out.
async function recover(error: AxiosError): Promise<AxiosResponse> {
  const status = error.response?.status;
  const original = error.config as RetriableConfig | undefined;

  if (status !== 401 || !original) {
    return Promise.reject(error);
  }

  // A 401 from /auth/refresh itself means the refresh token is bad —
  // chain compromised, revoked, or expired. Hard-logout, no retry.
  // Same for /auth/logout: don't loop logout calls.
  if (isAuthMaintenanceRequest(original.url)) {
    // Not if another session has replaced the refused one meanwhile.
    syncSession();
    const { refreshToken } = useAuthStore.getState();
    if (original.url?.endsWith('/auth/refresh') && refreshToken && String(original.data).includes(refreshToken)) {
      forceLogoutAndRedirect();
    }
    return Promise.reject(error);
  }

  // A wrong password, not a session that ran out.
  if (needsNoSession(original.url)) return Promise.reject(error);

  // A password change revokes the refresh token held here. Wait for the pair
  // it returns and use that, instead of refreshing with the old one.
  if (passwordChange && !original.url?.endsWith('/auth/password')) {
    await passwordChange.catch(() => {});
    const { token } = useAuthStore.getState();
    if (token && token !== sentToken(original)) return replay(original, error);
  }

  // The token was replaced after this request was sent, here or in another tab.
  // Not marked as a retry: if the new one has run out too, it can be refreshed.
  syncSession();
  const { token: current } = useAuthStore.getState();
  if (current && current !== sentToken(original)) {
    return sameSession(original) ? apiClient(original) : Promise.reject(error);
  }

  // Avoid infinite retry loops if the replayed request 401s again.
  if (original._retry) {
    forceLogoutAndRedirect();
    return Promise.reject(error);
  }

  // No refresh token held (e.g., very first login flow with a stale
  // access token in localStorage from before this feature) — original
  // forced-logout behavior is correct.
  if (!useAuthStore.getState().refreshToken) {
    forceLogoutAndRedirect();
    return Promise.reject(error);
  }

  const refreshed = await useAuthStore.getState().refresh();
  if (!refreshed) {
    // A refused refresh token has already logged the user out, above. With no
    // answer (offline, timeout) the session may be fine: only this one fails.
    return Promise.reject(error);
  }

  // Replay the original request. The request interceptor will read the
  // new access token from the store on its way out.
  return replay(original, error);
}

let passwordChange: Promise<void> | null = null;

// refreshSession is for a stream that got a 401. Like the interceptor above, it
// waits for a password change and uses its tokens. True means try again.
export const refreshSession = async (): Promise<boolean> => {
  if (passwordChange) {
    const { token: before } = useAuthStore.getState();
    await passwordChange.catch(() => {});
    const { token } = useAuthStore.getState();
    if (token !== before) return !!token;
  }
  return useAuthStore.getState().refresh();
};

// runPasswordChange keeps a password change from overlapping a token refresh or
// an org switch. `change` must store the new token pair before it resolves.
export const runPasswordChange = (change: () => Promise<void>): Promise<void> =>
  queueTokenWork(async () => {
    while (refreshInFlight()) await refreshInFlight();
    passwordChange = change();
    try {
      await passwordChange;
    } finally {
      passwordChange = null;
    }
  });
