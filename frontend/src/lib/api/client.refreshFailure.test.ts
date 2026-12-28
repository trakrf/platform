import { describe, it, expect, beforeEach, vi } from 'vitest';
import { AxiosError, type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios';
import toast from 'react-hot-toast';
import { apiClient } from './client';
import { useAuthStore } from '@/stores/authStore';
import { useTagStore } from '@/stores/tagStore';
import { setOrgToken } from '@/lib/auth/orgContext';
import { invalidateAllOrgScopedData } from '@/lib/cache/orgScopedCache';
import { SESSION_CHANGED } from '@/lib/auth/tokenOrg';

vi.mock('react-hot-toast', () => ({ default: { error: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/cache/orgScopedCache', () => ({
  invalidateAllOrgScopedData: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('@/lib/queryClient', () => ({ queryClient: {} }));

/**
 * A token for a user and org. The API client tells sessions apart by these
 * claims, so a token for another user or org is another session.
 */
const jwt = (user: number, org: number, ttl = 900) =>
  `h.${btoa(JSON.stringify({ user_id: user, current_org_id: org, exp: Math.floor(Date.now() / 1000) + ttl, n: ++tokens }))}.s`;
let tokens = 0;
const OLD_ACCESS = jwt(1, 10);
const OLD_ACCESS_2 = jwt(1, 10);
const MID_ACCESS = jwt(1, 10);
const STALE_ACCESS = jwt(1, 10);
const NEW_ACCESS = jwt(2, 20);
const ORG_A_ACCESS = jwt(1, 10);
const ORG_A_ACCESS_2 = jwt(1, 10);
const ORG_B_ACCESS = jwt(1, 7);

type Reply = { status: number; data?: unknown } | Promise<{ status: number; data?: unknown }>;

/** Answers each request from `routes` by method and path, and records it. */
function fakeServer(routes: Record<string, (config: InternalAxiosRequestConfig) => Reply>) {
  const calls: string[] = [];
  const adapter: AxiosAdapter = async (config) => {
    const key = `${config.method?.toUpperCase()} ${config.url}`;
    calls.push(key);
    const route = routes[key];
    const reply = await (route ? route(config) : { status: 404 });
    const response = { status: reply.status, statusText: '', data: reply.data ?? {}, headers: {}, config };
    if (reply.status >= 400) {
      throw new AxiosError(`status ${reply.status}`, 'ERR_BAD_REQUEST', config, null, response);
    }
    return response;
  };
  apiClient.defaults.adapter = adapter;
  return calls;
}

/** A request's status, or 'refused <status>': an AxiosError holds the adapter and cannot be reported. */
const outcome = (p: Promise<{ status: number }>) =>
  p.then(
    (r) => r.status,
    // No response: the client stopped an answer meant for an earlier session.
    (e: AxiosError) => (e.response ? `refused ${e.response.status}` : e.message)
  );

const user = { id: 1, email: 'test@example.com', name: 'Test', created_at: '', updated_at: '' };

/** A login that answers with the "new" session; the profile fetch after it finds nothing. */
const loginRoute = {
  'POST /auth/login': () => ({
    status: 200,
    data: { data: { access_token: NEW_ACCESS, refresh_token: 'new-refresh', user: { ...user, id: 2 } } },
  }),
};

/** The refresh tokens sent to logout. A login revokes the one it replaces; the new one must never be. */
let revoked: string[] = [];
const revokeRoute = {
  'POST /auth/logout': (config: InternalAxiosRequestConfig) => {
    revoked.push(JSON.parse(config.data).refresh_token);
    return { status: 200 };
  },
};

/**
 * When the refresh token is refused, what the app does depends on what the
 * screen shows. A user shown as logged in is told the session expired and taken
 * to the login page. A user already shown as signed out (a page load with an
 * expired access token) only loses the stored session: no toast and no
 * redirect away from the Scan screen. A refusal for a session that has since
 * been replaced by a new login must leave the new one alone.
 */
describe('a refused refresh token', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    window.location.hash = '#scan';
    revoked = [];
  });

  it('while the user is shown as signed out, ends the session without a toast or a redirect', async () => {
    useAuthStore.setState({ token: null, refreshToken: 'old-refresh', user, isAuthenticated: false });
    fakeServer({
      'GET /lookup/tag': () => ({ status: 401 }),
      'POST /auth/refresh': () => ({ status: 401 }),
      'POST /auth/logout': () => ({ status: 200 }),
    });

    expect(await outcome(apiClient.get('/lookup/tag'))).toBe('refused 401');

    await vi.waitFor(() => expect(useAuthStore.getState().refreshToken).toBeNull());
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
  });

  it('on a page load with an expired access token, ends the session the server refused and clears the org data', async () => {
    useAuthStore.setState({ token: jwt(1, 10, -60), refreshToken: 'old-refresh', user, isAuthenticated: false });
    useTagStore.getState().setTags([
      { epc: 'AAAA0001', count: 1, rssi: -55, source: 'rfid', type: 'asset', assetId: 11, assetName: 'Pump A' },
    ]);
    const calls = fakeServer({ 'POST /auth/refresh': () => ({ status: 401 }), ...revokeRoute });

    useAuthStore.getState().initialize();

    expect(useAuthStore.getState().isResumingSession).toBe(true);
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));
    expect(calls).toContain('POST /auth/refresh');
    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.refreshToken).toBeNull();
    expect(auth.user).toBeNull();
    expect(auth.isAuthenticated).toBe(false);
    expect(invalidateAllOrgScopedData).toHaveBeenCalledWith(expect.anything(), 'auth-change', expect.anything());
    // Not on screen, and not stored either: the next load is signed out and would show them.
    expect(useTagStore.getState().tags[0].assetName).toBeUndefined();
    expect(localStorage.getItem('tag-storage')).not.toContain('Pump A');
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
    // A scan left on the list is looked up by the next test's session.
    useTagStore.setState({ tags: [], _lookupQueue: new Set<string>() });
  });

  it('while the user is shown as signed out, also drops a leftover access token with no refresh token', async () => {
    useAuthStore.setState({ token: STALE_ACCESS, refreshToken: null, user, isAuthenticated: false });
    fakeServer({ 'GET /lookup/tag': () => ({ status: 401 }) });

    expect(await outcome(apiClient.get('/lookup/tag'))).toBe('refused 401');

    expect(useAuthStore.getState().token).toBeNull();
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
  });

  it('while the user is shown as logged in, says so once and goes to the login page', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    const calls = fakeServer({
      'GET /assets': () => ({ status: 401 }),
      'GET /locations': () => ({ status: 401 }),
      'POST /auth/refresh': () => ({ status: 401 }),
      'POST /auth/logout': () => ({ status: 200 }),
    });

    await Promise.allSettled([apiClient.get('/assets'), apiClient.get('/locations')]);

    await vi.waitFor(() => expect(useAuthStore.getState().refreshToken).toBeNull());
    expect(calls.filter((c) => c === 'POST /auth/refresh')).toHaveLength(1);
    expect(window.location.hash).toBe('#login');
    // Every call names the same toast, so the two failed requests show one message.
    const ids = vi.mocked(toast.error).mock.calls.map(([, opts]) => (opts as { id?: string } | undefined)?.id);
    expect(ids.length).toBeGreaterThan(0);
    expect(new Set(ids).size).toBe(1);
    expect(ids[0]).toBeTruthy();
  });

  it('for a login that lands while the refresh is out, does not send the old request as the new user', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    let refuse: () => void = () => {};
    const calls = fakeServer({
      'GET /assets': () => ({ status: 401 }),
      'POST /auth/refresh': () => new Promise((resolve) => (refuse = () => resolve({ status: 401 }))),
      ...loginRoute,
      ...revokeRoute,
    });

    const request = outcome(apiClient.get('/assets'));
    await vi.waitFor(() => expect(calls).toContain('POST /auth/refresh'));
    await useAuthStore.getState().login('other@example.com', 'password');
    refuse();

    expect(await request).toBe(SESSION_CHANGED);
    expect(calls.filter((c) => c === 'GET /assets')).toHaveLength(1);
    expect(revoked).not.toContain('new-refresh');
    expect(useAuthStore.getState().refreshToken).toBe('new-refresh');
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('for a request sent before a new login, does not refresh or send it again as the new user', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    let refuseCreate: () => void = () => {};
    const calls = fakeServer({
      'POST /assets': () =>
        calls.filter((c) => c === 'POST /assets').length > 1
          ? { status: 401 }
          : new Promise((resolve) => (refuseCreate = () => resolve({ status: 401 }))),
      'POST /auth/refresh': () => ({ status: 200, data: { access_token: MID_ACCESS, refresh_token: 'mid-refresh' } }),
      ...loginRoute,
    });

    const create = outcome(apiClient.post('/assets', { name: 'Pump A' }));
    await vi.waitFor(() => expect(calls).toContain('POST /assets'));
    await useAuthStore.getState().login('other@example.com', 'password');
    refuseCreate();

    expect(await create).toBe(SESSION_CHANGED);
    expect(calls.filter((c) => c === 'POST /assets')).toHaveLength(1);
    expect(calls).not.toContain('POST /auth/refresh');
    expect(useAuthStore.getState().refreshToken).toBe('new-refresh');
  });

  it('for a session replaced while the retried request was out, leaves the new session alone', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    let refuseRetry: () => void = () => {};
    const calls = fakeServer({
      'GET /assets': (config) =>
        String(config.headers?.Authorization) === `Bearer ${MID_ACCESS}`
          ? new Promise((resolve) => (refuseRetry = () => resolve({ status: 401 })))
          : { status: 401 },
      'POST /auth/refresh': () => ({ status: 200, data: { access_token: MID_ACCESS, refresh_token: 'mid-refresh' } }),
      ...loginRoute,
      ...revokeRoute,
    });

    const request = outcome(apiClient.get('/assets'));
    await vi.waitFor(() => expect(calls.filter((c) => c === 'GET /assets')).toHaveLength(2));
    await useAuthStore.getState().login('other@example.com', 'password');
    refuseRetry();

    expect(await request).toBe(SESSION_CHANGED);
    expect(revoked).not.toContain('new-refresh');
    expect(useAuthStore.getState().refreshToken).toBe('new-refresh');
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
  });

  it('for a login that lands just after the refresh was refused, leaves the new session alone', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    fakeServer({
      'GET /assets': () => ({ status: 401 }),
      'POST /auth/refresh': () => ({ status: 401 }),
      ...loginRoute,
      ...revokeRoute,
    });
    // The login completes after the refusal, before the interceptor acts on it.
    const realRefresh = useAuthStore.getState().refresh;
    useAuthStore.setState({
      refresh: async () => {
        const refreshed = await realRefresh();
        await useAuthStore.getState().login('other@example.com', 'password');
        return refreshed;
      },
    });

    try {
      expect(await outcome(apiClient.get('/assets'))).toBe(SESSION_CHANGED);
    } finally {
      useAuthStore.setState({ refresh: realRefresh });
    }

    expect(revoked).not.toContain('new-refresh');
    expect(useAuthStore.getState().refreshToken).toBe('new-refresh');
    expect(useAuthStore.getState().isAuthenticated).toBe(true);
  });

  it('called directly, as the live-feed streams do, ends a session the server refused', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    fakeServer({ 'POST /auth/refresh': () => ({ status: 401 }) });

    expect(await useAuthStore.getState().refresh()).toBe(false);

    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.refreshToken).toBeNull();
    expect(auth.isAuthenticated).toBe(false);
  });

  it('for a refresh still out when the user logs out, says nothing and stays on the screen', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    let refuse: () => void = () => {};
    const calls = fakeServer({
      'GET /assets': () => ({ status: 401 }),
      'POST /auth/refresh': () => new Promise((resolve) => (refuse = () => resolve({ status: 401 }))),
      'POST /auth/logout': () => ({ status: 200 }),
    });

    const request = outcome(apiClient.get('/assets'));
    await vi.waitFor(() => expect(calls).toContain('POST /auth/refresh'));
    await useAuthStore.getState().logout();
    refuse();

    expect(await request).toBe('refused 401');
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
  });

  it('for a wrong password while a stored session waits to be retried, does not bring that session back', async () => {
    useAuthStore.setState({ token: null, refreshToken: 'old-refresh', user, isAuthenticated: false });
    const calls = fakeServer({
      'POST /auth/login': () => ({ status: 401 }),
      'POST /auth/refresh': () => ({ status: 200, data: { access_token: OLD_ACCESS_2, refresh_token: 'old-refresh-2' } }),
    });

    await useAuthStore.getState().login('someone@example.com', 'wrong').catch(() => {});

    expect(calls).not.toContain('POST /auth/refresh');
    expect(useAuthStore.getState().isAuthenticated).toBe(false);
  });

  it('for an org switch while the refresh is out, does not send the request again in the new org', async () => {
    useAuthStore.setState({ token: ORG_A_ACCESS, refreshToken: 'org-a-refresh', user, isAuthenticated: true });
    let answer: () => void = () => {};
    const calls = fakeServer({
      'POST /assets': () => ({ status: 401 }),
      'POST /auth/refresh': () =>
        new Promise((resolve) => (answer = () => resolve({ status: 200, data: { access_token: ORG_A_ACCESS_2, refresh_token: 'org-a-refresh-2' } }))),
      'POST /users/me/current-org': () => ({ status: 200, data: { access_token: ORG_B_ACCESS, refresh_token: 'org-b-refresh' } }),
    });

    const create = outcome(apiClient.post('/assets', { name: 'Pump A' }));
    await vi.waitFor(() => expect(calls).toContain('POST /auth/refresh'));
    await setOrgToken(7);
    answer();

    expect(await create).toBe(SESSION_CHANGED);
    expect(calls.filter((c) => c === 'POST /assets')).toHaveLength(1);
    expect(useAuthStore.getState().token).toBe(ORG_B_ACCESS);
  });

  it('called directly while the user is shown as logged in, says the session expired and goes to the login page', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    fakeServer({ 'POST /auth/refresh': () => ({ status: 401 }) });

    expect(await useAuthStore.getState().refresh()).toBe(false);

    expect(toast.error).toHaveBeenCalledWith('Session expired. Please log in again.', { id: 'session-expired' });
    expect(window.location.hash).toBe('#login');
  });
});

/**
 * A refresh with no answer (a slow connection, the 15 s timeout, offline) says
 * nothing about the session. Only the failed request is refused.
 */
describe('a refresh that gets no answer', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    window.location.hash = '#scan';
  });

  it('keeps a signed-in session, and does not revoke the refresh token', async () => {
    useAuthStore.setState({ token: OLD_ACCESS, refreshToken: 'old-refresh', user, isAuthenticated: true });
    const calls = fakeServer({
      'GET /assets': () => ({ status: 401 }),
      'POST /auth/refresh': () => {
        throw new AxiosError('timeout of 15000ms exceeded', 'ECONNABORTED');
      },
      'POST /auth/logout': () => ({ status: 200 }),
    });

    expect(await outcome(apiClient.get('/assets'))).toBe('refused 401');

    expect(calls).not.toContain('POST /auth/logout');
    const auth = useAuthStore.getState();
    expect(auth.refreshToken).toBe('old-refresh');
    expect(auth.isAuthenticated).toBe(true);
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
  });
});
