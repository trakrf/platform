/**
 * Two tabs: the session modules loaded twice, sharing one localStorage, one set of
 * locks and one server.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AxiosError, type InternalAxiosRequestConfig } from 'axios';

vi.mock('react-hot-toast', () => ({ default: { error: vi.fn(), success: vi.fn() } }));

const invalidate = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock('@/lib/cache/orgScopedCache', () => ({ invalidateAllOrgScopedData: invalidate }));
vi.mock('@/lib/queryClient', () => ({ queryClient: { resetQueries: vi.fn() } }));

type Claims = { user_id: number; current_org_id: number; exp: number; n: number };
let n = 0;
const jwt = (user: number, org: number, ttl = 900) =>
  `h.${btoa(JSON.stringify({ user_id: user, current_org_id: org, exp: Math.floor(Date.now() / 1000) + ttl, n: ++n }))}.s`;
const claims = (token: string): Claims => JSON.parse(atob(token.split('.')[1]));

/** A server whose refresh tokens work once; a second use ends every session, as the real one does. */
class Server {
  live = new Map<string, { user: number; org: number }>();
  spent = new Set<string>();
  seen: { key: string; token: string }[] = [];
  hold: Record<string, Promise<void>> = {};

  issue(user: number, org: number, ttl?: number) {
    const refresh_token = `refresh-${++n}`;
    this.live.set(refresh_token, { user, org });
    return { access_token: jwt(user, org, ttl), refresh_token };
  }

  answer(key: string, token: string, body: Record<string, unknown>): { status: number; data?: unknown } {
    const refresh = String(body.refresh_token);
    if (key === 'POST /auth/refresh') {
      if (this.spent.has(refresh)) this.live.clear();
      const session = this.live.get(refresh);
      if (!session) return { status: 401 };
      this.live.delete(refresh);
      this.spent.add(refresh);
      return { status: 200, data: this.issue(session.user, session.org) };
    }
    if (key === 'POST /auth/logout') {
      this.live.delete(refresh);
      return { status: 200 };
    }
    if (key === 'POST /auth/login') {
      return { status: 200, data: { data: { ...this.issue(2, 20), user: { id: 2, email: 'b@example.com' } } } };
    }
    if (!token || claims(token).exp * 1000 < Date.now()) return { status: 401 };
    const { user_id, current_org_id } = claims(token);
    if (key === 'POST /users/me/current-org') return { status: 200, data: this.issue(user_id, Number(body.org_id)) };
    if (key === 'GET /users/me') return { status: 200, data: { data: { id: user_id, current_org: { id: current_org_id }, orgs: [] } } };
    return { status: 200 };
  }

  adapter = async (config: InternalAxiosRequestConfig) => {
    const key = `${config.method?.toUpperCase()} ${config.url}`;
    const token = String(config.headers.Authorization ?? '').replace('Bearer ', '');
    this.seen.push({ key, token });
    const reply = this.answer(key, token, config.data ? JSON.parse(config.data) : {});
    await this.hold[key];
    const response = { status: reply.status, statusText: '', data: reply.data ?? {}, headers: {}, config };
    if (reply.status >= 400) throw new AxiosError(`status ${reply.status}`, 'ERR_BAD_REQUEST', config, null, response);
    return response;
  };

  sent = (key: string) => this.seen.filter((s) => s.key === key);
}

function fakeLocks() {
  let last: Promise<unknown> = Promise.resolve();
  return {
    request: (_name: string, _options: unknown, work: () => Promise<unknown>) => {
      const run = last.then(work);
      last = run.catch(() => {});
      return run;
    },
  };
}

const setLocks = (value: unknown) => Object.defineProperty(navigator, 'locks', { value, configurable: true });

const listeners: [string, EventListener][] = [];
async function openTab(server: Server) {
  vi.resetModules();
  const { apiClient } = await import('@/lib/api/client');
  const { useAuthStore } = await import('@/stores/authStore');
  const { setOrgToken, ensureOrgContext } = await import('@/lib/auth/orgContext');
  apiClient.defaults.adapter = server.adapter;
  const state = () => useAuthStore.getState();
  state().initialize();
  await state().fetchProfile();
  return { api: apiClient, state, set: useAuthStore.setState, setOrgToken, ensureOrgContext };
}

const store = (pair: { access_token: string; refresh_token: string }, user = 1) =>
  localStorage.setItem(
    'auth-storage',
    JSON.stringify({ state: { token: pair.access_token, refreshToken: pair.refresh_token, user: { id: user } }, version: 0 })
  );
const stored = () => JSON.parse(localStorage.getItem('auth-storage')!).state;
/** What the browser does in the other tabs after a write. Each tab ignores what it already knows. */
const deliverEvents = () => window.dispatchEvent(new StorageEvent('storage', { key: 'auth-storage' }));
const settle = () => new Promise((r) => setTimeout(r, 20));

describe('one session in two tabs', () => {
  let server: Server;

  beforeEach(() => {
    localStorage.clear();
    invalidate.mockClear();
    server = new Server();
    setLocks(fakeLocks());
    const add = window.addEventListener.bind(window);
    vi.spyOn(window, 'addEventListener').mockImplementation((type: string, fn: never) => {
      listeners.push([type, fn]);
      add(type, fn);
    });
  });

  afterEach(() => {
    listeners.splice(0).forEach(([type, fn]) => window.removeEventListener(type, fn));
    vi.restoreAllMocks();
    setLocks(undefined);
  });

  const twoTabs = async (ttl?: number) => {
    store(server.issue(1, 10, ttl));
    return [await openTab(server), await openTab(server)] as const;
  };

  it.each([true, false])('keeps both signed in when A refreshes, then B (event delivered: %s)', async (event) => {
    const [a, b] = await twoTabs();
    expect(await a.state().refresh()).toBe(true);
    if (event) deliverEvents();
    expect(await b.state().refresh()).toBe(true);
    expect((await a.api.get('/assets')).status).toBe(200);
    expect((await b.api.get('/assets')).status).toBe(200);
    expect(await a.state().refresh()).toBe(true);
  });

  it('spends the refresh token once when both tabs refresh together', async () => {
    const [a, b] = await twoTabs();
    expect(await Promise.all([a.state().refresh(), b.state().refresh()])).toEqual([true, true]);
    expect(server.sent('POST /auth/refresh')).toHaveLength(1);
    expect(b.state().token).toBe(a.state().token);
  });

  it('does not write an old session back when a tab changes something else', async () => {
    const [a, b] = await twoTabs();
    await a.state().refresh();
    b.set({ profileLoading: true });
    expect(stored().refreshToken).toBe(a.state().refreshToken);
  });

  it('does not write an old copy back after another tab switched org away and back', async () => {
    const [a, b] = await twoTabs();
    await a.setOrgToken(11);
    await a.setOrgToken(10);
    const newest = a.state().refreshToken;
    b.set({ profileLoading: true });
    expect(stored().refreshToken).toBe(newest);
    expect(await b.state().refresh()).toBe(true);
    expect(server.spent).toEqual(new Set([newest]));
  });

  it('does not give an old copy to a tab that starts without an access token', async () => {
    const [a, b] = await twoTabs();
    await a.state().refresh();
    a.set({ token: jwt(1, 10, -60) });
    const c = await openTab(server);
    expect(c.state().isAuthenticated).toBe(false);
    // Its access token still works, but its refresh token is spent.
    b.set({ profileLoading: true });
    expect(await c.state().refresh()).toBe(true);
    expect((await c.api.get('/assets')).status).toBe(200);
  });

  it('refreshes for an org switch without waiting for its own lock', async () => {
    const [a] = await twoTabs();
    a.set({ token: jwt(1, 10, -60) });
    await a.setOrgToken(11);
    expect(claims(a.state().token!).current_org_id).toBe(11);
  });

  it('follows an org switch, and drops the old org', async () => {
    const [a, b] = await twoTabs();
    expect(b.state().profile?.current_org?.id).toBe(10);
    await a.setOrgToken(11);
    deliverEvents();
    expect(b.state().profile).toBeNull();
    await settle();
    expect(invalidate).toHaveBeenCalledWith(expect.anything(), 'org-switch', true);
    expect(b.state().profile?.current_org?.id).toBe(11);
  });

  it('refuses a request made for the org it was showing', async () => {
    const [a, b] = await twoTabs();
    await a.setOrgToken(11);
    await expect(b.api.post('/assets', {})).rejects.toThrow('changed meanwhile');
    expect(server.sent('POST /assets')).toHaveLength(0);
    await settle();
    expect((await b.api.get('/assets')).status).toBe(200);
  });

  it('refuses a save rather than switching the other tab back', async () => {
    const [a, b] = await twoTabs();
    await a.setOrgToken(11);
    await expect(b.ensureOrgContext()).rejects.toThrow('changed meanwhile');
    await settle();
    expect(await b.ensureOrgContext()).toBe(11);
    expect(server.sent('POST /users/me/current-org')).toHaveLength(1);
  });

  it('drops a profile that was on its way for the old org', async () => {
    const [a, b] = await twoTabs();
    let release!: () => void;
    server.hold['GET /users/me'] = new Promise((r) => (release = r));
    const late = b.state().fetchProfile();
    await settle();
    delete server.hold['GET /users/me'];
    await a.setOrgToken(11);
    deliverEvents();
    await settle();
    release();
    await late;
    expect(b.state().profile?.current_org?.id).toBe(11);
  });

  it('ends the session everywhere on logout, also after an org switch', async () => {
    const [a, b] = await twoTabs();
    await a.setOrgToken(11);
    deliverEvents();
    await a.state().logout();
    deliverEvents();
    expect(b.state()).toMatchObject({ token: null, refreshToken: null, user: null, isAuthenticated: false });
    b.set({ profileLoading: false });
    await settle();
    expect(stored()).toEqual({ token: null, refreshToken: null, user: null });
    expect((await openTab(server)).state().isAuthenticated).toBe(false);
    expect(server.live.size).toBe(0);
  });

  it('leaves a login alone that is made while a slow logout is still out', async () => {
    const [a, b] = await twoTabs();
    server.hold['POST /auth/logout'] = new Promise(() => {});
    await a.state().logout();
    deliverEvents();
    expect(stored().token).toBeNull();
    await b.state().login('b@example.com', 'pw');
    await settle();
    expect(stored().user.id).toBe(2);
    expect(b.state().isAuthenticated).toBe(true);
  });

  it('leaves the session alone when a login in another tab is refused', async () => {
    const [a] = await twoTabs();
    a.set({ token: jwt(1, 10, -60) });
    // Tab C finds the expired token on load and resumes the session first.
    const c = await openTab(server);
    await settle();
    const refreshes = server.sent('POST /auth/refresh').length;
    const answer = server.answer.bind(server);
    server.answer = (key, token, body) => (key === 'POST /auth/login' ? { status: 401 } : answer(key, token, body));
    await expect(c.state().login('t@example.com', 'typo')).rejects.toThrow();
    expect(server.sent('POST /auth/login')).toHaveLength(1);
    expect(server.sent('POST /auth/refresh')).toHaveLength(refreshes);
    expect((await a.api.get('/assets')).status).toBe(200);
  });

  it('ends the session a new login replaces', async () => {
    const [a] = await twoTabs();
    await a.state().login('b@example.com', 'pw');
    await a.state().logout();
    await settle();
    expect(server.live.size).toBe(0);
  });

  it.each(['has no org', 'gets no answer'])('drops the profile and data of the account a login replaces, when its profile %s', async (kind) => {
    const [a] = await twoTabs();
    expect(a.state().profile?.id).toBe(1);
    const answer = server.answer.bind(server);
    server.answer = (key, token, body) => {
      if (key !== 'GET /users/me') return answer(key, token, body);
      return kind === 'has no org' ? { status: 200, data: { data: { id: 2, current_org: null, orgs: [] } } } : { status: 503 };
    };
    await a.state().login('b@example.com', 'pw');
    expect(a.state().user?.id).toBe(2);
    expect(a.state().profile?.id).toBe(kind === 'has no org' ? 2 : undefined);
    expect(invalidate).toHaveBeenCalledWith(expect.anything(), 'org-switch', false);
    expect(server.sent('POST /users/me/current-org')).toHaveLength(0);
  });

  it('keeps a scan made after the session ran out when another user logs in', async () => {
    const [a] = await twoTabs();
    a.set({ token: jwt(1, 10, -60) });
    // Tab C tries the stored session on load and gets no answer before the login.
    server.hold['POST /auth/refresh'] = new Promise(() => {});
    const c = await openTab(server);
    expect(c.state().isAuthenticated).toBe(false);
    // Without an org, so that only the change of user can clear the first one's data.
    const answer = server.answer.bind(server);
    server.answer = (key, token, body) => (key === 'GET /users/me' ? { status: 503 } : answer(key, token, body));
    invalidate.mockClear();
    await c.state().login('b@example.com', 'pw');
    expect(invalidate).toHaveBeenCalledWith(expect.anything(), 'auth-change', false);
    expect(invalidate).not.toHaveBeenCalledWith(expect.anything(), 'org-switch', false);
  });

  it.each([true, false])('drops an answer for the old org, which also stops a save halfway (event delivered: %s)', async (event) => {
    const [a, b] = await twoTabs();
    let release!: () => void;
    server.hold['PUT /assets/1'] = new Promise((r) => (release = r));
    const save = b.api.put('/assets/1', {}).then(() => b.api.post('/assets/1/tags', {}));
    await settle();
    await a.setOrgToken(11);
    if (event) deliverEvents();
    release();
    // The server has done it: "try again" would do it twice.
    await expect(save).rejects.toThrow('reached the server');
    // From here, because the page that sent it is gone by now.
    const { default: toast } = await import('react-hot-toast');
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('reached the server'), expect.anything());
    expect(server.sent('POST /assets/1/tags')).toHaveLength(0);
    expect(claims(stored().token).current_org_id).toBe(11);
  });

  it.each([409, 401, 503])('also stops a save halfway when that step fails with %s', async (status) => {
    const [a, b] = await twoTabs();
    const answer = server.answer.bind(server);
    server.answer = (key, token, body) => (key === 'POST /assets/1/tags' ? { status } : answer(key, token, body));
    let release!: () => void;
    server.hold['POST /assets/1/tags'] = new Promise((r) => (release = r));
    const step = b.api.post('/assets/1/tags', {});
    await settle();
    await a.setOrgToken(11);
    deliverEvents();
    release();
    await expect(step).rejects.toThrow('changed meanwhile');
    expect(server.sent('POST /assets/1/tags')).toHaveLength(1);
  });

  it('keeps the real error when the session only ended', async () => {
    const [a] = await twoTabs();
    server.answer = () => ({ status: 503 });
    let release!: () => void;
    server.hold['GET /assets'] = new Promise((r) => (release = r));
    const late = a.api.get('/assets');
    await settle();
    await a.state().logout();
    release();
    await expect(late).rejects.toThrow('status 503');
  });

  it.each(['GET /assets', 'POST /lookup/tags'])('says nothing about a dropped read: %s', async (key) => {
    const [a, b] = await twoTabs();
    const { default: toast } = await import('react-hot-toast');
    vi.mocked(toast.error).mockClear();
    let release!: () => void;
    server.hold[key] = new Promise((r) => (release = r));
    const [method, url] = key.split(' ');
    const read = b.api.request({ method, url });
    await settle();
    await a.setOrgToken(11);
    release();
    await expect(read).rejects.toThrow('try again');
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('uses a newer token from another tab when a retried request is refused', async () => {
    const [a, b] = await twoTabs();
    const answer = server.answer.bind(server);
    // Every token but A's last one is too old for this route, as after a password change.
    server.answer = (key, token, body) => {
      if (key !== 'GET /strict') return answer(key, token, body);
      if (server.sent(key).length === 2) store(server.issue(1, 10));
      return { status: server.sent(key).length > 2 ? 200 : 401 };
    };
    expect((await b.api.get('/strict')).status).toBe(200);
    expect(b.state().isAuthenticated).toBe(true);
    expect(a.state().isAuthenticated).toBe(true);
  });

  it('saves the session once there is room again', async () => {
    const [a] = await twoTabs();
    const pair = server.issue(1, 10);
    const change = { token: pair.access_token, refreshToken: pair.refresh_token };
    const full = vi.spyOn(localStorage, 'setItem').mockImplementationOnce(() => {
      throw new Error('quota');
    });
    expect(() => a.set(change)).toThrow('quota');
    full.mockRestore();
    a.set({ profileLoading: false });
    expect(stored().refreshToken).toBe(pair.refresh_token);
  });

  it('loads the new profile again when the first try fails', async () => {
    const [a, b] = await twoTabs();
    await a.setOrgToken(11);
    const answer = server.answer.bind(server);
    server.answer = (key, token, body) => (key === 'GET /users/me' ? { status: 503 } : answer(key, token, body));
    deliverEvents();
    await settle();
    expect(b.state()).toMatchObject({ profile: null, takeovers: 1 });
    server.answer = answer;
    await vi.waitFor(() => expect(b.state().profile?.current_org?.id).toBe(11), { timeout: 4000 });
  });

  it.each([true, false])('asks the server whether the password must still change (it must: %s)', async (must) => {
    const answer = server.answer.bind(server);
    let flag = true;
    server.answer = (key, token, body) => {
      const reply = answer(key, token, body);
      if (key === 'GET /users/me' && reply.status === 200) Object.assign((reply.data as { data: object }).data, { must_change_password: flag });
      return reply;
    };
    // An admin set the flag after the login, so the stored user says false.
    const pair = server.issue(1, 10);
    const user = { id: 1, must_change_password: false };
    localStorage.setItem('auth-storage', JSON.stringify({ state: { token: pair.access_token, refreshToken: pair.refresh_token, user }, version: 0 }));
    const [a, b] = [await openTab(server), await openTab(server)];
    expect(a.state().profile?.must_change_password).toBe(true);

    flag = must; // false: the password was changed in tab B
    await b.state().refresh();
    deliverEvents();
    expect(a.state().profile?.must_change_password).toBe(true);
    await settle();
    expect(a.state().profile?.must_change_password).toBe(must);
  });

  it('counts a logout and login as another user as a change of the page', async () => {
    const [a, b] = await twoTabs();
    await a.state().logout();
    deliverEvents();
    await a.state().login('b@example.com', 'pw');
    deliverEvents();
    await settle();
    expect(b.state().user?.id).toBe(2);
    expect(b.state().takeovers).toBeGreaterThan(0);
  });

  it('leaves a tab alone that has not started its session, like the unsubscribe page', async () => {
    const [a, b] = await twoTabs();
    b.set({ isAuthenticated: false, profile: null });
    invalidate.mockClear();
    await a.state().refresh();
    deliverEvents();
    await settle();
    expect(b.state()).toMatchObject({ token: a.state().token, isAuthenticated: false, profile: null, takeovers: 0 });
    expect(invalidate).not.toHaveBeenCalled();
  });

  it('does not leave the org switcher busy when another tab switches meanwhile', async () => {
    const [a, b] = await twoTabs();
    const { useOrgStore } = await import('@/stores/orgStore'); // B's: the last tab opened
    let release!: () => void;
    server.hold['GET /users/me'] = new Promise((r) => (release = r));
    const switching = useOrgStore.getState().switchOrg(11);
    await settle();
    await a.setOrgToken(12);
    deliverEvents();
    delete server.hold['GET /users/me'];
    release();
    await switching;
    await settle();
    expect(useOrgStore.getState()).toMatchObject({ isLoading: false, currentOrg: { id: 12 } });
    expect(b.state().profile?.current_org?.id).toBe(12);
  });

  it('gives up on a tab that never releases the lock, and keeps the session', async () => {
    const [a] = await twoTabs();
    const { token } = a.state();
    vi.useFakeTimers();
    setLocks({
      request: (_n: string, { signal }: { signal: AbortSignal }) =>
        new Promise((_, reject) => signal.addEventListener('abort', () => reject(new Error('aborted')))),
    });
    const refresh = a.state().refresh();
    await vi.advanceTimersByTimeAsync(90001);
    // Sending the refresh token now could spend it twice, so this counts as no answer.
    expect(await refresh).toBe(false);
    expect(server.sent('POST /auth/refresh')).toHaveLength(0);
    expect(a.state()).toMatchObject({ token, isAuthenticated: true });

    // A login must not depend on the stuck tab.
    const login = a.state().login('b@example.com', 'pw');
    await vi.advanceTimersByTimeAsync(300000);
    vi.useRealTimers();
    await login;
    expect(a.state().user?.id).toBe(2);

    setLocks(fakeLocks());
    expect(await a.state().refresh()).toBe(true);
  });

  it('says the session expired once, and not to someone who logged out', async () => {
    const [a] = await twoTabs();
    const { default: toast } = await import('react-hot-toast');
    vi.mocked(toast.error).mockClear();
    let release!: () => void;
    server.hold['GET /assets'] = new Promise((r) => (release = r));
    server.answer = () => ({ status: 401 });
    const late = a.api.get('/assets').catch(() => {});
    await settle();
    await a.state().logout();
    release();
    await late;
    expect(toast.error).not.toHaveBeenCalled();

    // Shown as signed out with only a refresh token left, which the server refuses.
    a.set({ refreshToken: 'gone' });
    window.location.hash = '#scan';
    expect(await a.state().refresh()).toBe(false);
    expect(toast.error).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('#scan');
    expect(a.state().refreshToken).toBeNull();

    a.set({ token: jwt(1, 10), refreshToken: 'gone', isAuthenticated: true });
    await Promise.allSettled([a.api.get('/assets'), a.api.get('/locations')]);
    expect(toast.error).toHaveBeenCalled();
    expect(new Set(vi.mocked(toast.error).mock.calls.map(([, options]) => options?.id))).toEqual(new Set(['session-expired']));
    expect(window.location.hash).toBe('#login');
  });

  it('does not bring a session back when its refresh answers after a logout', async () => {
    const [a, b] = await twoTabs();
    let release!: () => void;
    server.hold['POST /auth/refresh'] = new Promise((r) => (release = r));
    const refresh = b.state().refresh();
    await settle();
    await a.state().logout();
    release();
    expect(await refresh).toBe(false);
    expect(b.state().token).toBeNull();
    expect(stored().token).toBeNull();
    expect(server.live.size).toBe(0);
  });

  it('takes over another user who signs in, and a refused refresh does not sign them out', async () => {
    const [a, b] = await twoTabs();
    let release!: () => void;
    server.live.clear();
    server.hold['POST /auth/refresh'] = new Promise((r) => (release = r));
    const refresh = b.state().refresh();
    await settle();
    const login = a.state().login('b@example.com', 'pw');
    await settle();
    release();
    await Promise.all([refresh, login]);
    await settle();
    expect(b.state().user?.id).toBe(2);
    expect(b.state().profile?.current_org?.id).toBe(20);
    expect(a.state().isAuthenticated).toBe(true);
    expect(stored().user.id).toBe(2);
  });

  it('keeps an open tab signed in when a new tab finds the access token run out', async () => {
    const [a] = await twoTabs();
    const expired = jwt(1, 10, -60);
    a.set({ token: expired });
    const c = await openTab(server);
    deliverEvents();
    expect(c.state().isAuthenticated).toBe(false);
    expect(a.state().isAuthenticated).toBe(true);
    expect((await a.api.get('/assets')).status).toBe(200);
    deliverEvents();
    expect(c.state().isAuthenticated).toBe(true);
    expect(c.state().user?.id).toBe(1);
  });

  it('signs in a signed-out tab and keeps its scan', async () => {
    const a = await openTab(server);
    const b = await openTab(server);
    await a.state().login('b@example.com', 'pw');
    invalidate.mockClear();
    deliverEvents();
    await settle();
    expect(b.state().isAuthenticated).toBe(true);
    expect(invalidate).not.toHaveBeenCalledWith(expect.anything(), 'org-switch', true);
  });

  it('works without locks, as on plain http', async () => {
    setLocks(undefined);
    const [a, b] = await twoTabs();
    expect(await a.state().refresh()).toBe(true);
    expect(await b.state().refresh()).toBe(true);
  });
});
