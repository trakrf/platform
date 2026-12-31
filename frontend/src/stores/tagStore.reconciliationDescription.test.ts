import { describe, it, expect, beforeEach, vi } from 'vitest';
import { useTagStore } from './tagStore';
import { useAuthStore } from './authStore';
import { lookupApi } from '@/lib/api/lookup';

vi.mock('@/lib/api/lookup', () => ({ lookupApi: { byTags: vi.fn() } }));
vi.mock('@/lib/auth/orgContext', () => ({
  ensureOrgContext: vi.fn().mockResolvedValue(42),
  refreshOrgToken: vi.fn().mockResolvedValue(true),
  getTokenOrgId: vi.fn().mockReturnValue(42),
  setOrgToken: vi.fn().mockResolvedValue(undefined),
}));

/**
 * A reconciliation CSV's description wins over the asset's, but only when the
 * row has one. A blank cell is no description, not an empty one.
 */
describe("a scanned asset's description", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    // Signed in before the tags exist, so the login re-enrichment has nothing to do.
    useAuthStore.setState({ isAuthenticated: true, token: 'access' });
    useTagStore.setState({ _lookupQueue: new Set(['AAAA0001']), _isLookupInProgress: false, _lookupTimer: null });
    vi.mocked(lookupApi.byTags).mockResolvedValue({
      data: { data: { AAAA0001: { asset: { id: 11, name: 'Pump A', external_key: 'ASSET-11', description: 'Main pump' } } } },
    } as any);
  });

  const lookUp = async (reconciliationDescription: string | undefined) => {
    useTagStore.setState({
      tags: [{ epc: 'AAAA0001', count: 1, rssi: -55, source: 'rfid', reconciliationDescription }],
    });
    await useTagStore.getState()._flushLookupQueue();
    return useTagStore.getState().tags[0].description;
  };

  it("is the asset's own when the CSV row's description cell is blank", async () => {
    expect(await lookUp('')).toBe('Main pump');
  });

  it("is the CSV row's when it has one", async () => {
    expect(await lookUp('From the CSV')).toBe('From the CSV');
  });
});
