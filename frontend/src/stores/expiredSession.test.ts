import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { jwtDecode } from 'jwt-decode';
import { useAuthStore } from './authStore';
import { useTagStore } from './tagStore';
import { authApi } from '@/lib/api/auth';
import { orgsApi } from '@/lib/api/orgs';
import { lookupApi } from '@/lib/api/lookup';
import { invalidateAllOrgScopedData } from '@/lib/cache/orgScopedCache';
import * as Sentry from '@sentry/react';

// Factories, not automocks: an automock loads the real module first, and the
// API modules pull in the axios client, which imports the auth store back.
vi.mock('jwt-decode', () => ({ jwtDecode: vi.fn() }));
vi.mock('@sentry/react', () => ({ setUser: vi.fn() }));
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

/**
 * A page load starts signed out (`isAuthenticated: false`) and lets
 * `initialize()` decide from the persisted token. When that token has expired,
 * the screen says "Log In", so nothing the org resolved the scan to may show:
 * only the EPCs the reader saw. This has to hold from the first moment, before
 * any refresh of the session has answered.
 */
describe('loading the app with an expired access token', () => {
  let endRefresh: () => void = () => {};

  afterEach(async () => {
    // A refresh left pending would be shared with the next test's call.
    endRefresh();
    await new Promise((r) => setTimeout(r, 0));
  });

  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    useAuthStore.setState({
      token: 'expired-access-token',
      refreshToken: 'persisted-refresh-token',
      user: {
        id: 1,
        email: 'test@example.com',
        name: 'Test',
        created_at: '2025-01-01T00:00:00Z',
        updated_at: '2025-01-01T00:00:00Z',
      },
      isAuthenticated: false,
    });
    vi.mocked(jwtDecode).mockReturnValue({ exp: Math.floor(Date.now() / 1000) - 60 });
    // The session refresh does not answer until the test ends: names must
    // already be gone while it is pending.
    endRefresh = () => {};
    vi.mocked(authApi.refresh).mockImplementation(
      () =>
        new Promise((_, reject) => {
          endRefresh = () => reject(new Error('test over'));
        })
    );
    useTagStore.getState().setTags([
      {
        epc: 'AAAA0001',
        count: 3,
        rssi: -55,
        source: 'rfid',
        type: 'asset',
        assetId: 11,
        assetName: 'Pump A',
        assetIdentifier: 'ASSET-11',
      },
      {
        epc: 'AAAA0002',
        count: 1,
        rssi: -70,
        source: 'rfid',
        type: 'location',
        locationId: 22,
        locationName: 'Bay 2',
      },
    ]);
  });

  it('shows no asset or location names from the stored scan list, and keeps the EPCs', () => {
    useAuthStore.getState().initialize();

    const tags = useTagStore.getState().tags;
    expect(tags.map((t) => t.epc)).toEqual(['AAAA0001', 'AAAA0002']);
    for (const tag of tags) {
      expect(tag.assetId).toBeUndefined();
      expect(tag.assetName).toBeUndefined();
      expect(tag.assetIdentifier).toBeUndefined();
      expect(tag.locationId).toBeUndefined();
      expect(tag.locationName).toBeUndefined();
    }
  });

  it('with a refresh token the server accepts, shows the user as logged in and looks the scan up again', async () => {
    vi.mocked(authApi.refresh).mockResolvedValue({
      data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);
    vi.mocked(lookupApi.byTags).mockResolvedValue({ data: { data: {} } } as any);

    useAuthStore.getState().initialize();

    await vi.waitFor(() => expect(useAuthStore.getState().isAuthenticated).toBe(true));
    const auth = useAuthStore.getState();
    expect(auth.token).toBe('new-access-token');
    expect(auth.refreshToken).toBe('new-refresh-token');
    expect(auth.user?.email).toBe('test@example.com');
    // The names were stripped while the refresh was pending; logging in has to
    // ask for them again, without a page refresh.
    await vi.waitFor(() => expect(lookupApi.byTags).toHaveBeenCalled());
  });

  it('sends only the user ID to Sentry when the session resumes, never the email', async () => {
    vi.mocked(authApi.refresh).mockResolvedValue({
      data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);
    vi.mocked(lookupApi.byTags).mockResolvedValue({ data: { data: {} } } as any);

    useAuthStore.getState().initialize();

    await vi.waitFor(() => expect(useAuthStore.getState().isAuthenticated).toBe(true));
    expect(Sentry.setUser).toHaveBeenCalled();
    for (const [arg] of vi.mocked(Sentry.setUser).mock.calls) {
      expect(arg).not.toHaveProperty('email');
    }
  });

  it('keeps the user when initialize() runs again while the refresh is pending', async () => {
    let answer: (v: unknown) => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(() => new Promise((r) => (answer = r)) as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);

    // React's StrictMode runs the mount effect twice in development.
    useAuthStore.getState().initialize();
    useAuthStore.getState().initialize();
    answer({ data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' } });

    await vi.waitFor(() => expect(useAuthStore.getState().isAuthenticated).toBe(true));
    expect(useAuthStore.getState().user?.email).toBe('test@example.com');
    expect(authApi.refresh).toHaveBeenCalledTimes(1);
  });

  it('does not let a late startup refresh replace a login made while it was pending', async () => {
    let answer: (v: unknown) => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(() => new Promise((r) => (answer = r)) as any);
    vi.mocked(authApi.login).mockResolvedValue({
      data: {
        data: {
          access_token: 'login-access-token',
          refresh_token: 'login-refresh-token',
          user: { id: 2, email: 'other@example.com', name: 'Other', created_at: '', updated_at: '' },
        },
      },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 2, email: 'other@example.com' } } } as any);

    useAuthStore.getState().initialize();
    await useAuthStore.getState().login('other@example.com', 'password');
    answer({ data: { access_token: 'stale-access-token', refresh_token: 'stale-refresh-token' } });
    await new Promise((r) => setTimeout(r, 0));

    const auth = useAuthStore.getState();
    expect(auth.refreshToken).toBe('login-refresh-token');
    expect(auth.token).not.toBe('stale-access-token');
    expect(auth.user?.email).toBe('other@example.com');
  });

  it('when the server rejects the refresh token, leaves no usable token and clears the stored org data', async () => {
    vi.mocked(authApi.refresh).mockRejectedValue({ response: { status: 401 } });

    useAuthStore.getState().initialize();

    await vi.waitFor(() =>
      expect(invalidateAllOrgScopedData).toHaveBeenCalledWith(expect.anything(), 'auth-change')
    );
    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.refreshToken).toBeNull();
    expect(auth.user).toBeNull();
    expect(auth.isAuthenticated).toBe(false);
    expect(useTagStore.getState().tags.every((t) => t.assetName === undefined && t.locationName === undefined)).toBe(true);
  });

  it('with no refresh token, leaves no usable token and clears the stored org data', async () => {
    useAuthStore.setState({ refreshToken: null });

    useAuthStore.getState().initialize();

    await vi.waitFor(() =>
      expect(invalidateAllOrgScopedData).toHaveBeenCalledWith(expect.anything(), 'auth-change')
    );
    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.refreshToken).toBeNull();
    expect(auth.user).toBeNull();
    expect(authApi.refresh).not.toHaveBeenCalled();
  });

  it('does not let a late startup refresh failure log out a login made while it was pending', async () => {
    let fail: (e: unknown) => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(() => new Promise((_, reject) => (fail = reject)) as any);
    vi.mocked(authApi.login).mockResolvedValue({
      data: {
        data: {
          access_token: 'login-access-token',
          refresh_token: 'login-refresh-token',
          user: { id: 2, email: 'other@example.com', name: 'Other', created_at: '', updated_at: '' },
        },
      },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 2, email: 'other@example.com' } } } as any);

    useAuthStore.getState().initialize();
    await useAuthStore.getState().login('other@example.com', 'password');
    fail({ response: { status: 401 } });
    await new Promise((r) => setTimeout(r, 0));

    const auth = useAuthStore.getState();
    expect(auth.isAuthenticated).toBe(true);
    expect(auth.refreshToken).toBe('login-refresh-token');
    expect(auth.user?.email).toBe('other@example.com');
  });

  it('does not log out a login that lands just after the startup refresh is refused', async () => {
    let fail: (e: unknown) => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(() => new Promise((_, reject) => (fail = reject)) as any);
    vi.mocked(authApi.login).mockResolvedValue({
      data: {
        data: {
          access_token: 'login-access-token',
          refresh_token: 'login-refresh-token',
          user: { id: 2, email: 'other@example.com', name: 'Other', created_at: '', updated_at: '' },
        },
      },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 2, email: 'other@example.com' } } } as any);

    useAuthStore.getState().initialize();
    // No wait between the two: the login's answer is in before the startup
    // code has acted on the refusal.
    fail({ response: { status: 401 } });
    const login = useAuthStore.getState().login('other@example.com', 'password');
    await login;
    await new Promise((r) => setTimeout(r, 0));

    const auth = useAuthStore.getState();
    expect(auth.isAuthenticated).toBe(true);
    expect(auth.refreshToken).toBe('login-refresh-token');
    expect(auth.user?.email).toBe('other@example.com');
  });

  it('stays logged out after a logout that lands just after the startup refresh was accepted', async () => {
    let answer: (v: unknown) => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(() => new Promise((r) => (answer = r)) as any);
    vi.mocked(authApi.logout).mockResolvedValue({} as any);

    useAuthStore.getState().initialize();
    answer({ data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' } });
    await useAuthStore.getState().logout();
    await new Promise((r) => setTimeout(r, 0));

    const auth = useAuthStore.getState();
    expect(auth.isAuthenticated).toBe(false);
    expect(auth.token).toBeNull();
  });

  it('with no answer from the server, keeps the refresh token and tries it again next time', async () => {
    vi.mocked(authApi.refresh).mockRejectedValueOnce(new Error('Network Error'));

    useAuthStore.getState().initialize();
    await new Promise((r) => setTimeout(r, 0));
    expect(useAuthStore.getState().isAuthenticated).toBe(false);
    expect(useAuthStore.getState().refreshToken).toBe('persisted-refresh-token');

    vi.mocked(authApi.refresh).mockResolvedValue({
      data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);
    useAuthStore.getState().initialize();
    await vi.waitFor(() => expect(useAuthStore.getState().isAuthenticated).toBe(true));
    expect(useAuthStore.getState().user?.email).toBe('test@example.com');
  });

  it('after a start with no answer, a later successful refresh shows the user as logged in', async () => {
    vi.mocked(authApi.refresh).mockRejectedValueOnce(new Error('Network Error'));
    useAuthStore.getState().initialize();
    await new Promise((r) => setTimeout(r, 0));

    vi.mocked(authApi.refresh).mockResolvedValue({
      data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);
    // What the 401 interceptor does for the next request.
    expect(await useAuthStore.getState().refresh()).toBe(true);

    expect(useAuthStore.getState().isAuthenticated).toBe(true);
    await vi.waitFor(() => expect(orgsApi.getProfile).toHaveBeenCalled());
  });

  it('says the session is still being checked while the refresh is out, and stops when it fails', async () => {
    let fail: (e: unknown) => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(() => new Promise((_, reject) => (fail = reject)) as any);

    useAuthStore.getState().initialize();
    expect(useAuthStore.getState().isResumingSession).toBe(true);
    fail({ response: { status: 401 } });

    await vi.waitFor(() => expect(useAuthStore.getState().isResumingSession).toBe(false));
  });

  it('after a reload while that refresh was still out, tries the stored refresh token again', async () => {
    // What the previous page load had stored: the expired token already gone.
    useAuthStore.setState({ token: null });
    vi.mocked(authApi.refresh).mockResolvedValue({
      data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);

    useAuthStore.getState().initialize();

    await vi.waitFor(() => expect(useAuthStore.getState().isAuthenticated).toBe(true));
    expect(useAuthStore.getState().user?.email).toBe('test@example.com');
  });
});

describe('loading the app with a malformed access token', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    useAuthStore.setState({
      token: 'not-a-jwt',
      refreshToken: 'persisted-refresh-token',
      user: { id: 1, email: 'test@example.com', name: 'Test', created_at: '', updated_at: '' },
      isAuthenticated: false,
    });
    vi.mocked(jwtDecode).mockImplementation(() => {
      throw new Error('Invalid token specified');
    });
  });

  it('tries the refresh token once and keeps the user, as for an expired token', async () => {
    vi.mocked(authApi.refresh).mockResolvedValue({
      data: { access_token: 'new-access-token', refresh_token: 'new-refresh-token' },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, email: 'test@example.com' } } } as any);

    useAuthStore.getState().initialize();
    useAuthStore.getState().initialize();

    await vi.waitFor(() => expect(useAuthStore.getState().isAuthenticated).toBe(true));
    expect(useAuthStore.getState().user?.email).toBe('test@example.com');
    expect(authApi.refresh).toHaveBeenCalledTimes(1);
  });

  it('with no refresh token, ends the session and clears the stored org data', async () => {
    useAuthStore.setState({ refreshToken: null });

    useAuthStore.getState().initialize();

    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.user).toBeNull();
    await vi.waitFor(() => expect(invalidateAllOrgScopedData).toHaveBeenCalledWith(expect.anything(), 'auth-change'));
  });
});
