import { describe, it, expect, beforeEach, vi } from 'vitest';
import { useAuthStore } from './authStore';
import { useTagStore } from './tagStore';
import { lookupApi } from '@/lib/api/lookup';
import { authApi } from '@/lib/api/auth';
import { SESSION_CHANGED } from '@/lib/auth/tokenOrg';

// Factories, not automocks: an automock loads the real module first, and the
// API modules pull in the axios client, which imports the auth store back.
vi.mock('@/lib/api/auth', () => ({
  authApi: { refresh: vi.fn(), login: vi.fn(), signup: vi.fn(), logout: vi.fn().mockResolvedValue({}) },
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

const user = { id: 1, email: 'test@example.com', name: 'Test', created_at: '', updated_at: '' };

const pumpA = {
  data: {
    data: {
      AAAA0001: { asset: { id: 11, name: 'Pump A', external_key: 'ASSET-11', description: 'Blue pump, bay 4' } },
    },
  },
};

const lookupDone = () => vi.waitFor(() => expect(useTagStore.getState()._isLookupInProgress).toBe(false));

/**
 * What the org resolved a scan to belongs to the session. When the session
 * ends, none of it may stay on the scan list, and none may arrive afterwards.
 * What the user brought themselves (a reconciliation CSV) is theirs and stays.
 */
describe('the scan list when the session ends', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    useAuthStore.setState({ token: null, refreshToken: null, user: null, isAuthenticated: false });
    useTagStore.setState({ _lookupQueue: new Set<string>(), _isLookupInProgress: false });
    useTagStore.getState().setTags([{ epc: 'AAAA0001', count: 1, rssi: -55, source: 'rfid', type: 'unknown' }]);
  });

  const logIn = () =>
    useAuthStore.setState({ token: 'live-access', refreshToken: 'live-refresh', user, isAuthenticated: true });

  const logInAgain = () => {
    vi.mocked(authApi.login).mockResolvedValue({
      data: { data: { access_token: 'next-access', refresh_token: 'next-refresh', user } },
    } as any);
    return useAuthStore.getState().login('test@example.com', 'password');
  };

  it('does not take names from a lookup that answers after the session ended', async () => {
    let refuse: (e: unknown) => void = () => {};
    vi.mocked(lookupApi.byTags).mockImplementation(() => new Promise((_, reject) => (refuse = reject)) as any);

    logIn();
    await vi.waitFor(() => expect(lookupApi.byTags).toHaveBeenCalled());
    await useAuthStore.getState().logout();
    // What the API client makes of an answer for a session that has ended.
    refuse(new Error(SESSION_CHANGED));
    await lookupDone();

    const [tag] = useTagStore.getState().tags;
    expect(tag.assetName).toBeUndefined();
    expect(tag.assetId).toBeUndefined();
    expect(tag.description).toBeUndefined();
  });

  it('drops the asset description the lookup added', async () => {
    vi.mocked(lookupApi.byTags).mockResolvedValue(pumpA as any);

    logIn();
    await vi.waitFor(() => expect(useTagStore.getState().tags[0].assetName).toBe('Pump A'));
    expect(useTagStore.getState().tags[0].description).toBe('Blue pump, bay 4');
    await useAuthStore.getState().logout();

    expect(useTagStore.getState().tags[0].description).toBeUndefined();
  });

  it('keeps a description from the reconciliation CSV', async () => {
    useTagStore.getState().mergeReconciliationTags([
      { epc: 'AAAA0001', description: 'Spare, from my list' } as any,
    ]);
    vi.mocked(lookupApi.byTags).mockResolvedValue({ data: { data: {} } } as any);

    logIn();
    await vi.waitFor(() => expect(lookupApi.byTags).toHaveBeenCalled());
    await lookupDone();
    await useAuthStore.getState().logout();

    expect(useTagStore.getState().tags[0].description).toBe('Spare, from my list');
  });

  it('keeps an asset ID from the reconciliation CSV on a row that matches no asset', async () => {
    // One row already scanned, one only on the list.
    useTagStore.getState().mergeReconciliationTags([
      { epc: 'AAAA0001', assetIdentifier: 'MY-0007', description: 'Spare, from my list' } as any,
      { epc: 'BBBB0002', assetIdentifier: 'MY-0008' } as any,
    ]);
    vi.mocked(lookupApi.byTags).mockResolvedValue({ data: { data: {} } } as any);

    logIn();
    await vi.waitFor(() => expect(lookupApi.byTags).toHaveBeenCalled());
    await lookupDone();
    await useAuthStore.getState().logout();

    expect(useTagStore.getState().tags.map((t) => t.assetIdentifier)).toEqual(['MY-0007', 'MY-0008']);
  });

  it('keeps an asset ID from the reconciliation CSV when a reload resumes the stored session', async () => {
    // One row already scanned, one only on the list.
    useTagStore.getState().mergeReconciliationTags([
      { epc: 'AAAA0001', assetIdentifier: 'MY-0007', description: 'Spare, from my list' } as any,
      { epc: 'BBBB0002', assetIdentifier: 'MY-0008' } as any,
    ]);
    let endRefresh: () => void = () => {};
    vi.mocked(authApi.refresh).mockImplementation(
      () => new Promise((_, reject) => (endRefresh = () => reject(new Error('test over')))) as any
    );
    useAuthStore.setState({ token: null, refreshToken: 'stored-refresh', user, isAuthenticated: false });

    useAuthStore.getState().initialize();

    expect(useAuthStore.getState().isResumingSession).toBe(true);
    expect(useTagStore.getState().tags.map((t) => t.assetIdentifier)).toEqual(['MY-0007', 'MY-0008']);
    endRefresh();
    await new Promise((r) => setTimeout(r, 0));
  });

  it('still looks the scan up for the next session when an old lookup fails late', async () => {
    let failOld: () => void = () => {};
    vi.mocked(lookupApi.byTags)
      .mockImplementationOnce(() => new Promise((_, reject) => (failOld = () => reject(new Error('offline')))) as any)
      .mockResolvedValue(pumpA as any);

    logIn();
    await vi.waitFor(() => expect(lookupApi.byTags).toHaveBeenCalledTimes(1));
    await useAuthStore.getState().logout();
    await logInAgain();
    failOld();

    await vi.waitFor(() => expect(useTagStore.getState().tags[0].assetName).toBe('Pump A'));
  });

  it('keeps a description from the reconciliation CSV through another lookup and logout', async () => {
    useTagStore.getState().mergeReconciliationTags([
      { epc: 'AAAA0001', description: 'Spare, from my list' } as any,
    ]);
    vi.mocked(lookupApi.byTags).mockResolvedValue(pumpA as any);

    logIn();
    await vi.waitFor(() => expect(useTagStore.getState().tags[0].assetName).toBe('Pump A'));
    expect(useTagStore.getState().tags[0].description).toBe('Spare, from my list');
    await useAuthStore.getState().logout();

    expect(useTagStore.getState().tags[0].description).toBe('Spare, from my list');
  });
});
