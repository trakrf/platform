import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { jwtDecode } from 'jwt-decode';
import { useAuthStore } from './authStore';
import { useTagStore } from './tagStore';
import { authApi } from '@/lib/api/auth';
import { orgsApi } from '@/lib/api/orgs';

// Factories, not automocks: an automock loads the real module first, and the
// API modules pull in the axios client, which imports the auth store back.
vi.mock('jwt-decode', () => ({ jwtDecode: vi.fn() }));
vi.mock('@sentry/react', () => ({ setUser: vi.fn() }));
vi.mock('react-hot-toast', () => ({ default: { error: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/api/auth', () => ({
  authApi: { refresh: vi.fn(), login: vi.fn(), signup: vi.fn(), logout: vi.fn() },
}));
vi.mock('@/lib/api/orgs', () => ({
  orgsApi: { getProfile: vi.fn(), setCurrentOrg: vi.fn() },
}));
vi.mock('@/lib/api/lookup', () => ({ lookupApi: { byTags: vi.fn() } }));
vi.mock('@/lib/auth/orgContext', () => ({
  ensureOrgContext: vi.fn().mockResolvedValue(42),
  refreshOrgToken: vi.fn().mockResolvedValue(true),
  getTokenOrgId: vi.fn().mockReturnValue(42),
  setOrgToken: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('@/lib/cache/orgScopedCache', () => ({
  invalidateAllOrgScopedData: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('@/lib/queryClient', () => ({ queryClient: {} }));

const user = { id: 1, email: 'a@example.com', name: 'A', created_at: '', updated_at: '' };
const userB = { id: 2, email: 'b@example.com', name: 'B', created_at: '', updated_at: '' };
const pair = (access: string, refresh: string) => ({ data: { access_token: access, refresh_token: refresh } }) as any;

let endRefresh: () => void = () => {};
const refreshNeverAnswers = () => {
  vi.mocked(authApi.refresh).mockImplementation(
    () => new Promise((_, reject) => (endRefresh = () => reject(new Error('test over'))))
  );
};

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  window.location.hash = '#scan';
  vi.mocked(authApi.refresh).mockReset();
  vi.mocked(authApi.logout).mockResolvedValue({} as any);
});

afterEach(async () => {
  // A refresh left pending would be shared with the next test's call.
  endRefresh();
  endRefresh = () => {};
  await new Promise((r) => setTimeout(r, 0));
});

/**
 * An earlier build stored `{token: null, user: null, refreshToken}` when it
 * found an expired access token. Devices that ran it come back with that.
 */
describe('a device an earlier build left with only a refresh token', () => {
  it('ends that session instead of resuming it with no user to show', () => {
    useAuthStore.setState({ token: null, refreshToken: 'old-refresh', user: null, isAuthenticated: false });

    useAuthStore.getState().initialize();

    const auth = useAuthStore.getState();
    expect(authApi.refresh).not.toHaveBeenCalled();
    expect(authApi.logout).toHaveBeenCalledWith('old-refresh');
    expect(auth.refreshToken).toBeNull();
    expect(auth.isAuthenticated).toBe(false);
    expect(auth.isResumingSession).toBe(false);
  });

  it('clears the stored asset and location names while the refresh is out, though no access token was stored', () => {
    useAuthStore.setState({ token: null, refreshToken: 'old-refresh', user, isAuthenticated: false });
    refreshNeverAnswers();
    useTagStore.getState().setTags([
      { epc: 'AAAA0001', count: 3, rssi: -55, source: 'rfid', type: 'asset', assetId: 11, assetName: 'Pump A' },
      { epc: 'AAAA0002', count: 1, rssi: -70, source: 'rfid', type: 'location', locationId: 5, locationName: 'Dock 3' },
    ]);

    useAuthStore.getState().initialize();

    const tags = useTagStore.getState().tags;
    expect(tags.map((t) => t.epc)).toEqual(['AAAA0001', 'AAAA0002']);
    expect(tags.map((t) => t.assetName ?? t.locationName ?? null)).toEqual([null, null]);
  });
});

/**
 * Tabs share the stored session, but each keeps its own copy in memory. The
 * server treats a second use of a refresh token as a replay and revokes the
 * whole chain, so a tab must never send one another tab has already used.
 */
describe('two tabs sharing one stored session', () => {
  afterEach(() => {
    delete (navigator as { locks?: unknown }).locks;
  });

  // Tokens named old, expired or org-a are the earlier ones; org-b is another org.
  beforeEach(() => {
    const now = Math.floor(Date.now() / 1000);
    vi.mocked(jwtDecode).mockImplementation(((t: string) => ({
      exp: /old|expired|org-a/.test(t) ? now - 60 : now + 900,
      current_org_id: t.startsWith('org-b') ? 8 : 7,
    })) as typeof jwtDecode);
  });

  const anotherTabRotated = (access: string, refresh: string) =>
    localStorage.setItem('auth-storage', JSON.stringify({ state: { token: access, refreshToken: refresh, user }, version: 0 }));

  it('uses the pair another tab already got, instead of sending the used refresh token again', async () => {
    useAuthStore.setState({ token: 'old-access', refreshToken: 'R1', user, isAuthenticated: true });
    anotherTabRotated('tab2-access', 'R2');

    expect(await useAuthStore.getState().refresh()).toBe(true);

    expect(authApi.refresh).not.toHaveBeenCalled();
    expect(useAuthStore.getState().token).toBe('tab2-access');
    expect(useAuthStore.getState().refreshToken).toBe('R2');
  });

  it('on a page load, resumes with the pair another tab got while this one waited for the lock', async () => {
    // The other tab holds the lock: this one's turn comes after it has stored its pair.
    const request = vi.fn((_name: string, _options: unknown, run: () => Promise<unknown>) => new Promise((r) => setTimeout(r, 0)).then(run));
    Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true });
    useAuthStore.setState({ token: 'expired-access', refreshToken: 'R1', user, isAuthenticated: false });

    useAuthStore.getState().initialize();
    anotherTabRotated('tab2-access', 'R2');
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

    expect(authApi.refresh).not.toHaveBeenCalled();
    expect(useAuthStore.getState().isAuthenticated).toBe(true);
    expect(useAuthStore.getState().refreshToken).toBe('R2');
  });

  it('never takes an older pair a tab with a stale copy wrote back: exchanges its own', async () => {
    useAuthStore.setState({ token: 'new-access', refreshToken: 'R2', user, isAuthenticated: true });
    anotherTabRotated('old-access', 'R1');
    vi.mocked(authApi.refresh).mockResolvedValue(pair('newer-access', 'R3'));

    expect(await useAuthStore.getState().refresh()).toBe(true);

    expect(authApi.refresh).toHaveBeenCalledWith('R2');
    expect(useAuthStore.getState().refreshToken).toBe('R3');
  });

  it("never takes another user's pair: exchanges its own refresh token", async () => {
    useAuthStore.setState({ token: 'old-access', refreshToken: 'R1', user, isAuthenticated: true });
    localStorage.setItem('auth-storage', JSON.stringify({ state: { token: 'b-access', refreshToken: 'B1', user: userB }, version: 0 }));
    vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R2'));

    expect(await useAuthStore.getState().refresh()).toBe(true);

    expect(authApi.refresh).toHaveBeenCalledWith('R1');
    expect(useAuthStore.getState().token).toBe('new-access');
  });

  it("never takes a pair for another org: exchanges its own, which an org switch leaves valid", async () => {
    useAuthStore.setState({ token: 'org-a-access', refreshToken: 'R1', user, isAuthenticated: true });
    anotherTabRotated('org-b-access', 'B1');
    vi.mocked(authApi.refresh).mockResolvedValue(pair('org-a-access-2', 'R2'));

    expect(await useAuthStore.getState().refresh()).toBe(true);

    expect(authApi.refresh).toHaveBeenCalledWith('R1');
    expect(useAuthStore.getState().token).toBe('org-a-access-2');
  });

  it('when the lock cannot be had, keeps the session and stops waiting', async () => {
    Object.defineProperty(navigator, 'locks', { value: { request: vi.fn().mockRejectedValue(new Error('AbortError')) }, configurable: true });
    useAuthStore.setState({ token: 'expired-access', refreshToken: 'R1', user, isAuthenticated: false });

    useAuthStore.getState().initialize();
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

    expect(authApi.refresh).not.toHaveBeenCalled();
    expect(useAuthStore.getState().refreshToken).toBe('R1');
  });

  it('does not send the old refresh token after a login made while it waited for the lock', async () => {
    let grant: () => void = () => {};
    const request = vi.fn((_name: string, _options: unknown, run: () => Promise<unknown>) => new Promise<void>((r) => (grant = r)).then(run));
    Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true });
    useAuthStore.setState({ token: 'old-access', refreshToken: 'R1', user, isAuthenticated: true });
    vi.mocked(authApi.login).mockResolvedValue({ data: { data: { access_token: 'b-access', refresh_token: 'b-refresh', user: userB } } } as any);
    vi.mocked(orgsApi.getProfile).mockRejectedValue(new Error('offline'));

    const refreshed = useAuthStore.getState().refresh();
    await useAuthStore.getState().login('b@example.com', 'password');
    grant();
    await refreshed;

    expect(authApi.refresh).not.toHaveBeenCalled();
    expect(useAuthStore.getState().refreshToken).toBe('b-refresh');
  });

  it('on a page load just after another tab got a new pair, does not write its old copy back over it', async () => {
    // Both tabs loaded holding R1, as when a browser restores them together; the other got R2 first.
    useAuthStore.setState({ token: 'expired-access', refreshToken: 'R1', user, isAuthenticated: false });
    anotherTabRotated('tab2-access', 'R2');
    vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R3'));

    useAuthStore.getState().initialize();
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

    expect(authApi.refresh).not.toHaveBeenCalledWith('R1');
    expect(useAuthStore.getState().isAuthenticated).toBe(true);
  });

  it.each([
    ['an older pair a tab with a stale copy wrote back', 'old-access'],
    ["another org's pair", 'org-b-access'],
  ])('on a page load, does not take %s', async (_case, storedAccess) => {
    useAuthStore.setState({ token: 'expired-access', refreshToken: 'R1', user, isAuthenticated: false });
    vi.mocked(jwtDecode).mockImplementation(((t: string) => ({
      exp: Math.floor(Date.now() / 1000) + (t === 'old-access' ? -120 : t === 'expired-access' ? -60 : 900),
      current_org_id: t.startsWith('org-b') ? 8 : 7,
    })) as typeof jwtDecode);
    anotherTabRotated(storedAccess, 'R0');
    vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R2'));

    useAuthStore.getState().initialize();
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

    expect(authApi.refresh).toHaveBeenCalledWith('R1');
    expect(authApi.refresh).not.toHaveBeenCalledWith('R0');
  });

  it('after taking a newer refresh token on a page load, does not take an older one written while it waits for the lock', async () => {
    let grant: () => void = () => {};
    const request = vi.fn((_name: string, _options: unknown, run: () => Promise<unknown>) => new Promise<void>((r) => (grant = r)).then(run));
    Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true });
    const now = Math.floor(Date.now() / 1000);
    const exps: Record<string, number> = { 'expired-access': now - 60, 'stale-access': now + 300, 'tab2-access': now + 900 };
    vi.mocked(jwtDecode).mockImplementation(((t: string) => ({ exp: exps[t] ?? now + 900, current_org_id: 7 })) as typeof jwtDecode);
    useAuthStore.setState({ token: 'expired-access', refreshToken: 'R0', user, isAuthenticated: false });
    anotherTabRotated('tab2-access', 'R2');
    vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R3'));

    useAuthStore.getState().initialize();
    // A tab with an old copy writes it back while this one waits for the lock.
    anotherTabRotated('stale-access', 'R1');
    grant();
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

    expect(authApi.refresh).toHaveBeenCalledWith('R2');
    expect(useAuthStore.getState().refreshToken).toBe('R3');
  });

  describe('on a page load while another tab is still resuming, with no access token stored', () => {
    let grant: () => void = () => {};
    beforeEach(() => {
      const request = vi.fn((_name: string, _options: unknown, run: () => Promise<unknown>) => new Promise<void>((r) => (grant = r)).then(run));
      Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true });
      useAuthStore.setState({ token: null, refreshToken: 'R1', user, isAuthenticated: false });
      vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R3'));
    });

    it('takes the pair the other tab got while this one waited for the lock', async () => {
      useAuthStore.getState().initialize();
      anotherTabRotated('tab2-access', 'R2');
      grant();
      await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

      expect(authApi.refresh).not.toHaveBeenCalled();
      expect(useAuthStore.getState().refreshToken).toBe('R2');
      expect(useAuthStore.getState().isAuthenticated).toBe(true);
    });

    it('does not take a stored pair whose access token has expired: exchanges its own', async () => {
      useAuthStore.getState().initialize();
      anotherTabRotated('old-access', 'R0');
      grant();
      await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));

      expect(authApi.refresh).toHaveBeenCalledWith('R1');
    });
  });

  it("a signed-in tab whose access token cannot be read never takes another org's pair", async () => {
    // A page load with no access token stored leaves no claims from the resume.
    useAuthStore.setState({ token: null, refreshToken: 'R0', user, isAuthenticated: false });
    vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R1'));
    useAuthStore.getState().initialize();
    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));
    const readable = vi.mocked(jwtDecode).getMockImplementation()!;
    vi.mocked(jwtDecode).mockImplementation(((t: string) => {
      if (t === 'unreadable') throw new Error('bad token');
      return readable(t);
    }) as typeof jwtDecode);
    useAuthStore.setState({ token: 'unreadable', refreshToken: 'R1', isAuthenticated: true });
    anotherTabRotated('org-b-access', 'R9');
    vi.mocked(authApi.refresh).mockResolvedValue(pair('next-access', 'R2'));

    await useAuthStore.getState().refresh();

    expect(authApi.refresh).toHaveBeenLastCalledWith('R1');
    expect(useAuthStore.getState().refreshToken).toBe('R2');
  });

  it('exchanges the refresh token under a lock the tabs share', async () => {
    const request = vi.fn((_name: string, _options: unknown, run: () => Promise<unknown>) => run());
    Object.defineProperty(navigator, 'locks', { value: { request }, configurable: true });
    useAuthStore.setState({ token: 'old-access', refreshToken: 'R1', user, isAuthenticated: true });
    vi.mocked(authApi.refresh).mockResolvedValue(pair('new-access', 'R2'));

    expect(await useAuthStore.getState().refresh()).toBe(true);

    expect(request).toHaveBeenCalledTimes(1);
    expect(authApi.refresh).toHaveBeenCalledWith('R1');
    expect(useAuthStore.getState().refreshToken).toBe('R2');
  });
});

/**
 * The stored session resumes in the background, so its profile can arrive
 * while someone else is logging in on the same device.
 */
describe('logging in while an earlier session is still loaded', () => {
  const previousProfile = { id: 1, current_org: { id: 7, name: 'Org A', role: 'admin' }, orgs: [] } as any;

  it.each([
    ['login', () => useAuthStore.getState().login('b@example.com', 'password')],
    ['signup', () => useAuthStore.getState().signup('b@example.com', 'password')],
  ])("%s does not keep the previous user's profile or switch to their org", async (action, run) => {
    useAuthStore.setState({ token: null, refreshToken: null, user, profile: previousProfile, isAuthenticated: false });
    const answer = { data: { data: { access_token: 'b-access', refresh_token: 'b-refresh', user: userB } } } as any;
    vi.mocked(action === 'login' ? authApi.login : authApi.signup).mockResolvedValue(answer);
    vi.mocked(orgsApi.getProfile).mockRejectedValue(new Error('offline'));

    await run();

    expect(useAuthStore.getState().profile).toBeNull();
    expect(orgsApi.setCurrentOrg).not.toHaveBeenCalled();
  });

  it.each([
    ['login', () => useAuthStore.getState().login('b@example.com', 'password')],
    ['signup', () => useAuthStore.getState().signup('b@example.com', 'password')],
  ])('%s while the stored session is still resuming ends the wait at once', async (action, run) => {
    useAuthStore.setState({ token: null, refreshToken: 'old-refresh', user, isAuthenticated: false });
    // The old refresh is refused once it does answer, which would end the
    // session it belonged to.
    vi.mocked(authApi.refresh).mockImplementation(
      () => new Promise((_, reject) => (endRefresh = () => reject({ response: { status: 401 } })))
    );
    useAuthStore.getState().initialize();
    expect(useAuthStore.getState().isResumingSession).toBe(true);
    const answer = { data: { data: { access_token: 'b-access', refresh_token: 'b-refresh', user: userB } } } as any;
    vi.mocked(action === 'login' ? authApi.login : authApi.signup).mockResolvedValue(answer);
    vi.mocked(orgsApi.getProfile).mockRejectedValue(new Error('offline'));

    await run();

    expect(useAuthStore.getState().isResumingSession).toBe(false);

    // The old refresh refused later leaves the new session as it is.
    endRefresh();
    await new Promise((r) => setTimeout(r, 0));
    const auth = useAuthStore.getState();
    expect(auth.isResumingSession).toBe(false);
    expect(auth.isAuthenticated).toBe(true);
    expect(auth.token).toBe('b-access');
    expect(auth.refreshToken).toBe('b-refresh');
  });
});
