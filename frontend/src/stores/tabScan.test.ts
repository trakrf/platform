/**
 * The saved scan is shared by all tabs. This tab follows a session change made in
 * another tab, and must not write its own tag list over the scan saved there.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { useAuthStore } from './authStore';
import { useTagStore, type TagInfo } from './tagStore';
import { apiClient } from '@/lib/api/client';

const jwt = (org: number, user = 1) =>
  `h.${btoa(JSON.stringify({ user_id: user, current_org_id: org, exp: Math.floor(Date.now() / 1000) + 900 }))}.s`;
const tag = (epc: string, extra: Partial<TagInfo> = {}): TagInfo =>
  ({ epc, count: 1, source: 'rfid', type: 'unknown', timestamp: 1, ...extra }) as TagInfo;

const otherTabSaves = (key: string, state: object) => localStorage.setItem(key, JSON.stringify({ state, version: 0 }));
const otherTabSavesScan = (tags: TagInfo[]) =>
  otherTabSaves('tag-storage', { tags, currentPage: 1, sortColumn: 'timestamp', sortDirection: 'desc' });
const otherTabSavesSession = (token: string | null) => {
  otherTabSaves('auth-storage', { token, refreshToken: token && 'r', user: token && { id: 1 } });
  window.dispatchEvent(new StorageEvent('storage', { key: 'auth-storage' }));
};
const savedEpcs = () => JSON.parse(localStorage.getItem('tag-storage')!).state.tags.map((t: TagInfo) => t.epc);
const epcs = () => useTagStore.getState().tags.map((t) => t.epc);
const settle = () => new Promise((r) => setTimeout(r, 300));

describe('the saved scan when another tab changes the session', () => {
  let lookedUp: string;

  beforeEach(async () => {
    lookedUp = '';
    apiClient.defaults.adapter = async (config) => {
      if (config.url?.includes('lookup')) lookedUp += config.url + (config.data ?? '');
      const data = config.url === '/users/me' ? { data: { id: 1, current_org: { id: 10 }, orgs: [] } } : { data: {} };
      return { status: 200, statusText: '', data, headers: {}, config };
    };
    vi.spyOn(console, 'log').mockImplementation(() => {});
    localStorage.removeItem('tag-storage');
    useTagStore.setState({ tags: [], clearedAt: 0 }); // first, or the login below looks the last test's tags up
    useAuthStore.setState({ token: jwt(10), refreshToken: 'r', isAuthenticated: true });
    await settle();
  });

  it('survives a logout there', async () => {
    otherTabSavesScan([tag('A1', { assetId: 5, assetName: 'Drill' }), tag('A2')]);
    otherTabSavesSession(null);
    await settle();
    expect(savedEpcs()).toEqual(['A1', 'A2']);
    expect(epcs()).toEqual(['A1', 'A2']);
    expect(useTagStore.getState().tags[0].assetName).toBeUndefined();
  });

  it.each(['logout', 'login'])('survives a %s here when another tab scanned more', async (change) => {
    const signedOut = { token: null, refreshToken: null, isAuthenticated: false };
    if (change === 'login') useAuthStore.setState(signedOut);
    useTagStore.setState({ tags: [tag('A1')] });
    otherTabSavesScan([tag('A1'), tag('A2'), tag('A3')]);
    if (change === 'logout') await useAuthStore.getState().logout();
    else useAuthStore.setState({ token: jwt(10), refreshToken: 'r', isAuthenticated: true });
    await settle();
    expect(savedEpcs()).toEqual(['A1', 'A2', 'A3']);
    expect(epcs()).toEqual(['A1', 'A2', 'A3']);
  });

  it.each(['here', 'there'])('keeps the tags of both tabs on a logout %s', async (where) => {
    useTagStore.setState({ tags: [tag('A1', { count: 9, timestamp: 5 }), tag('A2')] });
    otherTabSavesScan([tag('A1', { count: 2, timestamp: 3 }), tag('B1')]); // as sorting the table there does
    if (where === 'here') await useAuthStore.getState().logout();
    else otherTabSavesSession(null);
    await settle();
    expect(epcs().sort()).toEqual(['A1', 'A2', 'B1']);
    expect(useTagStore.getState().tags.find((t) => t.epc === 'A1')?.count).toBe(9);
    if (where === 'here') expect(savedEpcs().sort()).toEqual(['A1', 'A2', 'B1']);
  });

  it('does not bring back tags cleared here, but takes what was scanned there since', async () => {
    const now = Date.now();
    useTagStore.setState({ tags: [tag('OLD', { timestamp: now - 9000 })] });
    useTagStore.getState().clearTags();
    useTagStore.getState().addTag({ epc: 'MINE' });
    const stub = tag('CSV', { timestamp: undefined, source: 'reconciliation', reconciled: false });
    otherTabSavesScan([tag('OLD', { timestamp: now - 9000 }), stub, tag('THERE', { timestamp: now + 9000 })]);
    await useAuthStore.getState().logout();
    await settle();
    expect(epcs().sort()).toEqual(['MINE', 'THERE']);
    expect(savedEpcs().sort()).toEqual(['MINE', 'THERE']);
  });

  it('keeps the list on screen when another tab cleared its own', async () => {
    useTagStore.setState({ tags: [tag('A1')] });
    otherTabSaves('tag-storage', { tags: [], clearedAt: Date.now(), currentPage: 1 });
    await useAuthStore.getState().logout();
    await settle();
    expect(epcs()).toEqual(['A1']);
  });

  it.each(['scan', 'file'])('counts a scanned tag and its row from a file as one, found (%s is here)', async (here) => {
    const scanned = tag('000000000000000000010018', { timestamp: 5, count: 3 });
    const row = tag('10018', { timestamp: undefined, count: 0, source: 'reconciliation', reconciled: false, location: 'Bay 4' });
    useTagStore.setState({ tags: [here === 'scan' ? scanned : row] });
    otherTabSavesScan([here === 'scan' ? row : scanned]);
    await useAuthStore.getState().logout();
    await settle();
    expect(useTagStore.getState().tags).toHaveLength(1);
    expect(useTagStore.getState().tags[0]).toMatchObject({ epc: scanned.epc, count: 3, reconciled: true, location: 'Bay 4' });
  });

  it('keeps memory data that only the older read of a tag captured', async () => {
    useTagStore.setState({ tags: [tag('A1', { timestamp: 5, tid: 'E280', userData: 'BEEF' })] });
    otherTabSavesScan([tag('A1', { timestamp: 9, count: 7 })]);
    await useAuthStore.getState().logout();
    await settle();
    expect(useTagStore.getState().tags).toMatchObject([{ count: 7, tid: 'E280', userData: 'BEEF' }]);
  });

  it('keeps asset names on a page reload, which also starts the session', async () => {
    useAuthStore.setState({ isAuthenticated: false });
    useTagStore.setState({ tags: [tag('A1', { type: 'asset', assetId: 5, assetName: 'Drill' })] });
    useAuthStore.getState().initialize();
    expect(useAuthStore.getState().isAuthenticated).toBe(true);
    await settle();
    expect(useTagStore.getState().tags[0].assetName).toBe('Drill');
    expect(lookedUp).toBe('');
  });

  it('keeps tags here that did not fit in storage', async () => {
    useTagStore.setState({ tags: [tag('A1')] });
    const full = vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError');
    });
    expect(() => useTagStore.setState({ tags: [tag('A1'), tag('A2')] })).toThrow();
    full.mockRestore();
    await useAuthStore.getState().logout();
    await settle();
    expect(epcs()).toEqual(['A1', 'A2']);
  });

  it('can page through a longer scan it took over', async () => {
    otherTabSavesScan(Array.from({ length: 25 }, (_, i) => tag(`T${i}`)));
    otherTabSavesSession(null);
    useTagStore.getState().goToNextPage();
    expect(useTagStore.getState().currentPage).toBe(2);
    useTagStore.getState().goToLastPage();
    expect(useTagStore.getState().currentPage).toBe(3);
  });

  it('survives an org switch there, and this tab drops its own list', async () => {
    useTagStore.setState({ tags: [tag('OLD')] });
    otherTabSavesScan([tag('NEW')]);
    otherTabSavesSession(jwt(20));
    await settle();
    expect(savedEpcs()).toEqual(['NEW']);
    expect(epcs()).toEqual([]);
    useTagStore.getState().setDisplayFormat('hex');
    expect(savedEpcs()).toEqual(['NEW']);
  });

  it.each([[[]], [['NEW']]])('does not save the old list when the page remounts right after an org switch there (%j saved there)', async (there) => {
    useTagStore.setState({ tags: Array.from({ length: 25 }, (_, i) => tag(`OLD${i}`, { assetName: 'Drill' })), currentPage: 2 });
    otherTabSavesScan(there.map((epc) => tag(epc)));
    otherTabSavesSession(jwt(20));
    useTagStore.getState().setCurrentPage(1); // as the scan screen does when it mounts
    await settle();
    expect(savedEpcs()).toEqual(there);
    expect(epcs()).toEqual([]);
  });

  it('survives a login there, and this tab looks all of it up', async () => {
    useAuthStore.setState({ token: null, refreshToken: null, isAuthenticated: false });
    await settle();
    otherTabSavesScan([tag('A1', { type: 'asset', assetId: 5 }), tag('A2')]);
    otherTabSavesSession(jwt(10));
    await settle();
    expect(savedEpcs()).toEqual(['A1', 'A2']);
    expect(epcs()).toEqual(['A1', 'A2']);
    expect(lookedUp).toContain('A1');
    expect(lookedUp).toContain('A2');
  });
});
