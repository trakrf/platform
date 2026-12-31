import { describe, it, expect, beforeEach, vi } from 'vitest';
import { useAuthStore } from './authStore';
import { authApi } from '@/lib/api/auth';
import { orgsApi } from '@/lib/api/orgs';
import { setOrgToken } from '@/lib/auth/orgContext';
import { SESSION_CHANGED } from '@/lib/auth/tokenOrg';

// Factories, not automocks: an automock loads the real module first, and the
// API modules pull in the axios client, which imports the auth store back.
vi.mock('@/lib/api/auth', () => ({
  authApi: { refresh: vi.fn(), login: vi.fn(), signup: vi.fn(), logout: vi.fn() },
}));
vi.mock('@/lib/api/orgs', () => ({
  orgsApi: { getProfile: vi.fn(), setCurrentOrg: vi.fn() },
}));
vi.mock('@/lib/cache/orgScopedCache', () => ({
  invalidateAllOrgScopedData: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('@/lib/queryClient', () => ({ queryClient: {} }));

const userA = { id: 1, email: 'a@example.com', name: 'A', created_at: '', updated_at: '' };
const userB = { id: 2, email: 'b@example.com', name: 'B', created_at: '', updated_at: '' };

const logInB = () => {
  vi.mocked(authApi.login).mockResolvedValue({
    data: { data: { access_token: 'b-access', refresh_token: 'b-refresh', user: userB } },
  } as any);
  return useAuthStore.getState().login('b@example.com', 'password');
};

/**
 * Work started for one session that answers late must not change the session
 * that is current by then: not restore one that ended, and not end or
 * overwrite one that replaced it.
 */
describe('a session replaced while work for it was still out', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    useAuthStore.setState({
      token: 'a-access',
      refreshToken: 'a-refresh',
      user: userA,
      isAuthenticated: true,
      profile: null,
    });
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 2, current_org: null } } } as any);
  });

  it('a logout still waiting on the server does not end a login made meanwhile', async () => {
    let revoked: (v: unknown) => void = () => {};
    vi.mocked(authApi.logout).mockImplementation(() => new Promise((r) => (revoked = r)) as any);

    const loggingOut = useAuthStore.getState().logout();
    await logInB();
    revoked({});
    await loggingOut;

    const auth = useAuthStore.getState();
    expect(auth.isAuthenticated).toBe(true);
    expect(auth.refreshToken).toBe('b-refresh');
  });

  it("an org token from the login's org step does not bring back a session that has ended", async () => {
    useAuthStore.setState({ token: null, refreshToken: null, user: null, isAuthenticated: false });
    vi.mocked(authApi.login).mockResolvedValue({
      data: { data: { access_token: 'a-access', refresh_token: 'a-refresh', user: userA } },
    } as any);
    vi.mocked(orgsApi.getProfile).mockResolvedValue({ data: { data: { id: 1, current_org: { id: 5 } } } } as any);
    let answer: (v: unknown) => void = () => {};
    vi.mocked(orgsApi.setCurrentOrg).mockImplementation(() => new Promise((r) => (answer = r)) as any);
    vi.mocked(authApi.logout).mockResolvedValue({} as any);

    const loggingIn = useAuthStore.getState().login('a@example.com', 'password');
    await vi.waitFor(() => expect(orgsApi.setCurrentOrg).toHaveBeenCalled());
    await useAuthStore.getState().logout();
    answer({ data: { access_token: 'a-org-access', refresh_token: 'a-org-refresh' } });
    await loggingIn.catch(() => {});

    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.refreshToken).toBeNull();
  });

  it('an org switch answered after logout does not bring back the session', async () => {
    let answer: (v: unknown) => void = () => {};
    vi.mocked(orgsApi.setCurrentOrg).mockImplementation(() => new Promise((r) => (answer = r)) as any);
    vi.mocked(authApi.logout).mockResolvedValue({} as any);

    const switching = setOrgToken(5);
    await vi.waitFor(() => expect(orgsApi.setCurrentOrg).toHaveBeenCalled());
    await useAuthStore.getState().logout();
    answer({ data: { access_token: 'a-org-access', refresh_token: 'a-org-refresh' } });
    await switching.catch(() => {});

    const auth = useAuthStore.getState();
    expect(auth.token).toBeNull();
    expect(auth.refreshToken).toBeNull();
  });

  it("a profile answered after logout and a new login does not replace the new user's", async () => {
    let refuseA: (e: unknown) => void = () => {};
    vi.mocked(orgsApi.getProfile)
      .mockImplementationOnce(() => new Promise((_, reject) => (refuseA = reject)) as any)
      .mockResolvedValue({ data: { data: { id: 2, email: 'b@example.com', current_org: null } } } as any);
    vi.mocked(authApi.logout).mockResolvedValue({} as any);

    const fetchingA = useAuthStore.getState().fetchProfile();
    await useAuthStore.getState().logout();
    await logInB();
    // What the API client makes of user A's profile answered after B logged in.
    refuseA(new Error(SESSION_CHANGED));
    await fetchingA;

    expect(useAuthStore.getState().profile?.id).toBe(2);
    expect(orgsApi.setCurrentOrg).not.toHaveBeenCalled();
  });
});
