import { describe, it, expect, beforeEach, vi } from 'vitest';
import { AxiosError, type InternalAxiosRequestConfig } from 'axios';
import { apiClient, refreshSession } from '@/lib/api/client';
import { invalidateAllOrgScopedData } from '@/lib/cache/orgScopedCache';
import { useAuthStore } from '@/stores/authStore';
import { changePassword } from './changePassword';
import { setOrgToken } from './orgContext';

vi.mock('react-hot-toast', () => ({ default: { error: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/cache/orgScopedCache', () => ({
  invalidateAllOrgScopedData: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('@/lib/queryClient', () => ({ queryClient: {} }));

type Reply = { status: number; data?: unknown };
type Route = (config: InternalAxiosRequestConfig) => Reply | Promise<Reply>;

/** Answers requests by method and path, and returns the list it fills. */
function fakeServer(routes: Record<string, Route>) {
  const calls: string[] = [];
  apiClient.defaults.adapter = async (config) => {
    const key = `${config.method?.toUpperCase()} ${config.url}`;
    calls.push(key);
    const reply = await (routes[key]?.(config) ?? { status: 404 });
    const response = { status: reply.status, statusText: '', data: reply.data ?? {}, headers: {}, config };
    if (reply.status >= 400) throw new AxiosError(`status ${reply.status}`, 'ERR_BAD_REQUEST', config, null, response);
    return response;
  };
  return calls;
}

const jwt = (org: number, id: string) => `h.${btoa(JSON.stringify({ current_org_id: org, id }))}.s`;
const OLD = jwt(1, 'old');
const REFRESHED = jwt(1, 'refreshed');
const NEW = jwt(1, 'new');

const pair = (access: string, refresh: string): Reply => ({
  status: 200,
  data: { access_token: access, refresh_token: refresh },
});
const assets: Route = (c) => ({ status: c.headers.Authorization === `Bearer ${OLD}` ? 401 : 200 });
const tick = () => new Promise((r) => setTimeout(r, 0));

describe('changePassword', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    useAuthStore.persist.clearStorage();
    window.location.hash = '#profile';
    useAuthStore.setState({ token: OLD, refreshToken: 'old-refresh', isAuthenticated: true, user: null, profile: null });
  });

  it('makes a request that fails meanwhile wait for the new tokens', async () => {
    let answer!: (r: Reply) => void;
    const calls = fakeServer({
      'PUT /auth/password': () => new Promise<Reply>((r) => (answer = r)),
      'GET /assets': assets,
      'POST /auth/refresh': () => ({ status: 401 }),
    });

    const change = changePassword('old', 'new');
    await tick();
    const request = apiClient.get('/assets');
    await tick();
    answer(pair(NEW, 'new-refresh'));

    await change;
    expect((await request).status).toBe(200);
    expect(calls).not.toContain('POST /auth/refresh');
    expect(useAuthStore.getState()).toMatchObject({ token: NEW, refreshToken: 'new-refresh' });
  });

  it('waits for a refresh already in flight, so its answer cannot land last', async () => {
    let answer!: (r: Reply) => void;
    const calls = fakeServer({
      'PUT /auth/password': () => pair(NEW, 'new-refresh'),
      'GET /assets': assets,
      'POST /auth/refresh': () => new Promise<Reply>((r) => (answer = r)),
    });

    const request = apiClient.get('/assets');
    await tick();
    const change = changePassword('old', 'new');
    await tick();
    expect(calls).not.toContain('PUT /auth/password');
    answer(pair(REFRESHED, 'refreshed'));

    await Promise.all([request, change]);
    expect(useAuthStore.getState()).toMatchObject({ token: NEW, refreshToken: 'new-refresh' });
  });

  it('refreshes for itself when its own access token has expired', async () => {
    fakeServer({
      'PUT /auth/password': (c) =>
        c.headers.Authorization === `Bearer ${OLD}` ? { status: 401 } : pair(NEW, 'new-refresh'),
      'POST /auth/refresh': () => pair(REFRESHED, 'refreshed'),
    });

    await changePassword('old', 'new');
    expect(useAuthStore.getState()).toMatchObject({ token: NEW, refreshToken: 'new-refresh' });
  });

  it('does not resend a request in the org the server moved the session to', async () => {
    let answer!: (r: Reply) => void;
    const calls = fakeServer({
      'PUT /auth/password': () => new Promise<Reply>((r) => (answer = r)),
      'POST /assets': assets,
    });

    const change = changePassword('old', 'new');
    await tick();
    const create = apiClient.post('/assets').then(() => 'sent', () => 'refused');
    await tick();
    answer(pair(jwt(2, 'moved'), 'new-refresh'));

    await change;
    expect(await create).toBe('refused');
    expect(calls.filter((c) => c === 'POST /assets')).toHaveLength(1);
  });

  it('waits for an org switch in flight and changes the password in the new org', async () => {
    let answer!: (r: Reply) => void;
    let changedWith: unknown;
    fakeServer({
      'POST /users/me/current-org': () => new Promise<Reply>((r) => (answer = r)),
      'PUT /auth/password': (c) => {
        changedWith = c.headers.Authorization;
        return pair(jwt(2, 'new'), 'new-refresh');
      },
    });

    const change = Promise.all([setOrgToken(2), changePassword('old', 'new')]);
    await tick();
    expect(changedWith).toBeUndefined();
    answer(pair(jwt(2, 'switched'), 'switched-refresh'));

    await change;
    expect(changedWith).toBe(`Bearer ${jwt(2, 'switched')}`);
    expect(useAuthStore.getState()).toMatchObject({ token: jwt(2, 'new'), refreshToken: 'new-refresh' });
    expect(invalidateAllOrgScopedData).not.toHaveBeenCalled();
  });

  it('loads the new org when the server moved the session to one', async () => {
    const profile = { id: 7, current_org: { id: 2 } };
    fakeServer({
      'PUT /auth/password': () => pair(jwt(2, 'moved'), 'new-refresh'),
      'GET /users/me': () => ({ status: 200, data: { data: profile } }),
    });

    await changePassword('old', 'new');
    expect(useAuthStore.getState().profile).toEqual(profile);
    expect(invalidateAllOrgScopedData).toHaveBeenCalled();
  });

  it('keeps the profile of a user who has no org left', async () => {
    const profile = { id: 7, current_org: null };
    fakeServer({
      'PUT /auth/password': () => pair(jwt(0, 'no org'), 'new-refresh'),
      'GET /users/me': () => ({ status: 200, data: { data: profile } }),
    });

    await changePassword('old', 'new');
    expect(useAuthStore.getState().profile).toEqual(profile);
  });

  it('loads the new org again when the first try fails', async () => {
    const profile = { id: 7, current_org: { id: 2 } };
    let tries = 0;
    fakeServer({
      'PUT /auth/password': () => pair(jwt(2, 'moved'), 'new-refresh'),
      'GET /users/me': () => (++tries === 1 ? { status: 500 } : { status: 200, data: { data: profile } }),
    });

    await changePassword('old', 'new');
    await vi.waitFor(() => expect(useAuthStore.getState().profile).toEqual(profile));
  });

  it('does not bring the session back after a logout', async () => {
    let answer!: (r: Reply) => void;
    let revoked: unknown;
    fakeServer({
      'PUT /auth/password': () => new Promise<Reply>((r) => (answer = r)),
      'POST /auth/logout': (c) => {
        revoked = JSON.parse(c.data).refresh_token;
        return { status: 200 };
      },
    });

    const change = changePassword('old', 'new');
    await tick();
    await useAuthStore.getState().logout();
    answer(pair(NEW, 'new-refresh'));

    await change;
    expect(useAuthStore.getState()).toMatchObject({ token: null, refreshToken: null });
    expect(revoked).toBe('new-refresh');
  });

  it('waits for a refresh a live feed started itself', async () => {
    let answer!: (r: Reply) => void;
    const calls = fakeServer({
      'PUT /auth/password': () => pair(NEW, 'new-refresh'),
      'POST /auth/refresh': () => new Promise<Reply>((r) => (answer = r)),
    });

    const refresh = useAuthStore.getState().refresh();
    const change = changePassword('old', 'new');
    await tick();
    expect(calls).toEqual(['POST /auth/refresh']);
    answer(pair(REFRESHED, 'refreshed'));

    await Promise.all([refresh, change]);
    expect(useAuthStore.getState()).toMatchObject({ token: NEW, refreshToken: 'new-refresh' });
  });

  it('makes a live feed that fails meanwhile wait for the new tokens', async () => {
    let answer!: (r: Reply) => void;
    const calls = fakeServer({
      'PUT /auth/password': () => new Promise<Reply>((r) => (answer = r)),
    });

    const change = changePassword('old', 'new');
    await tick();
    const refreshed = refreshSession();
    await tick();
    answer(pair(NEW, 'new-refresh'));

    await change;
    expect(await refreshed).toBe(true);
    expect(calls).toEqual(['PUT /auth/password']);
  });

  it('stays signed in when a refresh gets no answer, and signs out when it is refused', async () => {
    let refused = false;
    fakeServer({
      'GET /assets': () => ({ status: 401 }),
      'POST /auth/refresh': (c) => {
        if (refused) return { status: 401 };
        throw new AxiosError('timeout', 'ECONNABORTED', c);
      },
    });

    await expect(apiClient.get('/assets')).rejects.toThrow();
    expect(useAuthStore.getState()).toMatchObject({ token: OLD, refreshToken: 'old-refresh' });

    refused = true;
    await expect(apiClient.get('/assets')).rejects.toThrow();
    await tick();
    expect(useAuthStore.getState().token).toBeNull();
  });

  it('says the password may have changed when no answer arrives', async () => {
    fakeServer({
      'PUT /auth/password': (c) => {
        throw new AxiosError('Network Error', 'ERR_NETWORK', c);
      },
    });

    await expect(changePassword('old', 'new')).rejects.toThrow('may already be changed');
  });

  it('is not sent for a user who signed in while it waited', async () => {
    let answer!: (r: Reply) => void;
    const calls = fakeServer({ 'POST /auth/refresh': () => new Promise<Reply>((r) => (answer = r)) });
    useAuthStore.setState({ user: { id: 1 } as never });

    const refresh = useAuthStore.getState().refresh();
    const change = changePassword('old', 'new');
    await tick();
    useAuthStore.setState({ user: { id: 2 } as never });
    answer(pair(REFRESHED, 'refreshed'));

    await refresh;
    await expect(change).rejects.toThrow('not changed');
    expect(calls).not.toContain('PUT /auth/password');
  });

  it('does not resend a request as a user who signed in meanwhile', async () => {
    const as = (user: number) => `h.${btoa(JSON.stringify({ user_id: user, current_org_id: 1 }))}.s`;
    useAuthStore.setState({ token: as(1) });
    const calls = fakeServer({
      'POST /assets': () => ({ status: 401 }),
      'POST /auth/refresh': () => pair(as(2), 'other-user'),
    });

    await expect(apiClient.post('/assets')).rejects.toThrow();
    expect(calls.filter((c) => c === 'POST /assets')).toHaveLength(1);
  });

  it('says the password may be changed after a gateway error', async () => {
    fakeServer({ 'PUT /auth/password': () => ({ status: 504 }) });
    await expect(changePassword('old', 'new')).rejects.toThrow('may already be changed');
  });

  it('does not store an org switch answered after another user logged in', async () => {
    let answer!: (r: Reply) => void;
    let revoked: unknown;
    fakeServer({
      'POST /users/me/current-org': () => new Promise<Reply>((r) => (answer = r)),
      'POST /auth/logout': (c) => {
        revoked = JSON.parse(c.data).refresh_token;
        return { status: 200 };
      },
    });
    useAuthStore.setState({ user: { id: 1 } as never });

    const change = setOrgToken(2);
    await tick();
    useAuthStore.setState({ token: NEW, refreshToken: 'b-refresh', user: { id: 2 } as never });
    answer(pair(jwt(2, 'switched'), 'a-refresh'));

    await expect(change).rejects.toThrow('session ended');
    expect(useAuthStore.getState()).toMatchObject({ token: NEW, refreshToken: 'b-refresh' });
    expect(revoked).toBe('a-refresh');
  });

  it('reports a failure the server explained as a failure', async () => {
    fakeServer({
      'PUT /auth/password': () => ({ status: 500, data: { error: { detail: 'An unexpected error occurred' } } }),
    });
    await expect(changePassword('old', 'new')).rejects.toThrow('status 500');
  });

  it('leaves the profile alone when no change was forced', async () => {
    const profile = { id: 7, current_org: { id: 1 }, must_change_password: false } as never;
    useAuthStore.setState({ profile });
    fakeServer({ 'PUT /auth/password': () => pair(NEW, 'new-refresh') });

    await changePassword('old', 'new');
    expect(useAuthStore.getState().profile).toBe(profile);
  });

  it('drops the old org when the new one cannot be loaded', async () => {
    useAuthStore.setState({ profile: { id: 7, current_org: { id: 1 } } as never });
    fakeServer({
      'PUT /auth/password': () => pair(jwt(2, 'moved'), 'new-refresh'),
      'GET /users/me': () => ({ status: 500 }),
    });

    await changePassword('old', 'new');
    expect(useAuthStore.getState().profile).toBeNull();
  });

  it('still resends a request that was sent without a token', async () => {
    fakeServer({
      'GET /assets': (c) => ({ status: c.headers.Authorization === `Bearer ${REFRESHED}` ? 200 : 401 }),
      'POST /auth/refresh': () => pair(REFRESHED, 'refreshed'),
    });
    useAuthStore.setState({ token: null }); // it had run out when the page loaded

    expect((await apiClient.get('/assets')).status).toBe(200);
  });
});
