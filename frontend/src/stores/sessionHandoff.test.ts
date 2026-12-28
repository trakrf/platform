import { beforeEach, describe, expect, it, vi } from 'vitest';
import { useAuthStore } from './authStore';
import { useTagStore, type TagInfo } from './tagStore';
import { apiClient } from '@/lib/api/client';

const jwt = (org: number, age = 900, n = 0) =>
  `h.${btoa(JSON.stringify({ user_id: 1, current_org_id: org, n, exp: Math.floor(Date.now() / 1000) + age }))}.s`;
const user = { id: 1 } as never;
const settle = (ms = 300) => new Promise((r) => setTimeout(r, ms));
const store = (key: string, state: object) => localStorage.setItem(key, JSON.stringify({ state, version: 0 }));
const otherTabSession = (state: object) => {
  store('auth-storage', state);
  window.dispatchEvent(new StorageEvent('storage', { key: 'auth-storage' }));
};
let sent: string[]; let refresh: (body: string) => Promise<unknown>;

describe('taking over the session another tab left', () => {
  beforeEach(async () => {
    sent = [];
    refresh = async () => { throw new Error('unset'); };
    apiClient.defaults.adapter = async (config) => {
      if (config.url === '/auth/refresh') { sent.push(String(config.data)); return (await refresh(String(config.data))) as never; }
      const data = config.url === '/users/me' ? { data: { id: 1, current_org: { id: 10 }, orgs: [] } } : { data: {} };
      return { status: 200, statusText: '', data, headers: {}, config };
    };
    vi.spyOn(console, 'log').mockImplementation(() => {});
    localStorage.removeItem('tag-storage');
    useTagStore.setState({ tags: [], clearedAt: 0 });
    useAuthStore.setState({ token: jwt(10), refreshToken: 'R1', user, isAuthenticated: true, isResumingSession: false });
    await settle();
  });

  it('CSV description survives a logout in the other tab when the read is newer here', async () => {
    const t = (x: Partial<TagInfo>) => ({ epc: 'A1', count: 1, source: 'rfid', type: 'unknown', ...x }) as TagInfo;
    useTagStore.setState({ tags: [t({ timestamp: 9 })] });
    store('tag-storage', { tags: [t({ timestamp: 5, description: 'Spare', reconciliationDescription: 'Spare', assetIdentifier: 'X-1', reconciliationAssetIdentifier: 'X-1' })], currentPage: 1 });
    otherTabSession({ token: null, refreshToken: null, user: null });
    await settle();
    expect(useTagStore.getState().tags[0]).toMatchObject({ epc: 'A1', description: 'Spare', assetIdentifier: 'X-1' });
  });

  it('uses the refresh token another tab left when its page load got no answer', async () => {
    otherTabSession({ token: null, refreshToken: 'R5', user: { id: 1 } });
    refresh = async () => { throw new Error('stop here'); };
    await useAuthStore.getState().refresh();
    expect(sent).toHaveLength(1);
    expect(sent[0]).toContain('R5');
  });

  it('a refresh token taken from another tab that lands in another org counts as an org change', async () => {
    useTagStore.setState({ tags: [{ epc: 'A1', count: 1, source: 'rfid', type: 'unknown', timestamp: 9 } as TagInfo] });
    const takeoversBefore = useAuthStore.getState().takeovers;
    // The other tab's newer scan, saved for the org it switched to.
    store('tag-storage', { tags: [{ epc: 'B1', count: 1, source: 'rfid', type: 'unknown', timestamp: 20 }], clearedAt: 0, currentPage: 1 });
    otherTabSession({ token: null, refreshToken: 'R5', user: { id: 1 } });
    refresh = async () => ({ status: 200, statusText: '', headers: {}, config: { headers: {} }, data: { access_token: jwt(20), refresh_token: 'R6', expires_in: 900 } });
    expect(await useAuthStore.getState().refresh()).toBe(true);
    await settle();
    expect(useAuthStore.getState().takeovers).toBe(takeoversBefore + 1);
    expect(useTagStore.getState().tags).toHaveLength(0);
    expect(JSON.parse(localStorage.getItem('tag-storage')!).state.tags).toMatchObject([{ epc: 'B1' }]);
  });

  it('gives way to the refresh token another tab leaves while this refresh is out', async () => {
    refresh = async () => {
      otherTabSession({ token: null, refreshToken: 'R5', user: { id: 1 } });
      await settle(50);
      return { status: 200, statusText: '', headers: {}, config: { headers: {} }, data: { access_token: jwt(10, 900, 3), refresh_token: 'R1b', expires_in: 900 } };
    };
    const tokenBefore = useAuthStore.getState().token;
    expect(await useAuthStore.getState().refresh()).toBe(false);
    expect(useAuthStore.getState()).toMatchObject({ token: tokenBefore, refreshToken: 'R5' });
  });

  it('keeps the refresh token another tab left while this refresh is out, when the refresh fails', async () => {
    refresh = async () => {
      otherTabSession({ token: null, refreshToken: 'R5', user: { id: 1 } });
      await settle(50);
      throw new Error('no answer');
    };
    expect(await useAuthStore.getState().refresh()).toBe(false);
    expect(useAuthStore.getState().refreshToken).toBe('R5');
  });

  // Last: its refresh never answers, so a refresh in a later test would wait on it.
  it('stops waiting for the resume once another tab logs in', async () => {
    useAuthStore.setState({ token: jwt(10, -60), isAuthenticated: false });
    refresh = () => new Promise(() => {}); // hangs
    useAuthStore.getState().initialize();
    await settle();
    expect(useAuthStore.getState().isResumingSession).toBe(true);
    otherTabSession({ token: jwt(10, 900, 2), refreshToken: 'R9', user: { id: 1 } });
    await settle();
    expect(useAuthStore.getState().isAuthenticated).toBe(true);
    expect(useAuthStore.getState().isResumingSession).toBe(false);
  });
});
