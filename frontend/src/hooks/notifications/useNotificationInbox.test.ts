import React, { type ReactNode } from 'react';
import { renderHook, waitFor, act } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { useNotificationInbox, useInboxMutations, INBOX_POLL_MS } from './useNotificationInbox';
import { notificationsApi } from '@/lib/api/notifications';
import type { InboxItem, ListInboxResponse } from '@/types/notifications';

vi.mock('@/lib/api/notifications');
vi.mock('@/lib/auth/orgContext');

const mockOrgState = { currentOrg: { id: 7, name: 'Test Org' } };
vi.mock('@/stores/orgStore', () => ({
  useOrgStore: Object.assign(
    vi.fn((selector) => (selector ? selector(mockOrgState) : mockOrgState)),
    { getState: () => mockOrgState },
  ),
}));

const item = (id: number, viewed_at: string | null = null): InboxItem => ({
  id,
  asset_id: 1,
  asset_name: 'Forklift',
  type: 'alarm',
  title: `Alert ${id}`,
  body: 'body',
  sent_at: '2026-12-01T00:00:00Z',
  viewed_at,
});

const page = (items: InboxItem[], unread: number, perPage: number): ListInboxResponse => ({
  data: items,
  pagination: { total: items.length, page: 1, per_page: perPage },
  unread_count: unread,
});

const BELL_KEY = ['notificationInbox', 7, { page: 1, per_page: 5 }];
const SCREEN_KEY = ['notificationInbox', 7, { page: 1, per_page: 20 }];

const createClient = () =>
  new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });

const wrapperFor = (queryClient: QueryClient) =>
  function Wrapper({ children }: { children: ReactNode }) {
    return React.createElement(QueryClientProvider, { client: queryClient }, children);
  };

// A promise the test settles by hand, to look at the cache mid-request.
function deferred() {
  let resolve!: () => void;
  let reject!: (err: unknown) => void;
  const promise = new Promise<void>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe('useNotificationInbox', () => {
  beforeEach(() => vi.clearAllMocks());

  it('fetches the requested page under an org and page scoped key', async () => {
    vi.mocked(notificationsApi.listInbox).mockResolvedValue({
      data: page([item(1), item(2, '2026-12-02T00:00:00Z')], 1, 20),
    } as never);
    const queryClient = createClient();

    const { result } = renderHook(() => useNotificationInbox({ live: true, perPage: 20 }), {
      wrapper: wrapperFor(queryClient),
    });

    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(notificationsApi.listInbox).toHaveBeenCalledWith({
      page: 1,
      per_page: 20,
    });
    expect(result.current.items).toHaveLength(2);
    expect(result.current.unreadCount).toBe(1);
    expect(result.current.total).toBe(2);
    expect(queryClient.getQueryData(SCREEN_KEY)).toBeDefined();
  });

  it.each([
    [false, INBOX_POLL_MS],
    [true, false],
  ])('with live=%s polls at %s', async (live, interval) => {
    vi.mocked(notificationsApi.listInbox).mockResolvedValue({
      data: page([], 0, 5),
    } as never);
    const queryClient = createClient();

    renderHook(() => useNotificationInbox({ live }), {
      wrapper: wrapperFor(queryClient),
    });

    const query = queryClient.getQueryCache().find({ queryKey: BELL_KEY });
    expect(query).toBeDefined();
    expect((query!.options as { refetchInterval?: unknown }).refetchInterval).toBe(interval);
  });

  it('refetches every 15 seconds only while not live', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      vi.mocked(notificationsApi.listInbox).mockResolvedValue({
        data: page([], 0, 5),
      } as never);
      const queryClient = createClient();

      const { rerender } = renderHook(({ live }) => useNotificationInbox({ live }), {
        initialProps: { live: false },
        wrapper: wrapperFor(queryClient),
      });
      await waitFor(() => expect(notificationsApi.listInbox).toHaveBeenCalledTimes(1));

      await act(() => vi.advanceTimersByTimeAsync(INBOX_POLL_MS));
      expect(notificationsApi.listInbox).toHaveBeenCalledTimes(2);

      rerender({ live: true });
      await act(() => vi.advanceTimersByTimeAsync(INBOX_POLL_MS * 3));
      expect(notificationsApi.listInbox).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('useInboxMutations', () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    vi.clearAllMocks();
    queryClient = createClient();
    queryClient.setQueryData(BELL_KEY, page([item(1), item(2, '2026-12-02T00:00:00Z')], 3, 5));
    queryClient.setQueryData(
      SCREEN_KEY,
      page([item(1), item(2, '2026-12-02T00:00:00Z'), item(3)], 3, 20),
    );
  });

  const renderMutations = () =>
    renderHook(() => useInboxMutations(), { wrapper: wrapperFor(queryClient) }).result;

  const cached = (key: unknown[]) => queryClient.getQueryData<ListInboxResponse>(key)!;

  it('marks an entry viewed in every cached page before the request resolves', async () => {
    const request = deferred();
    vi.mocked(notificationsApi.viewInboxItem).mockReturnValue(request.promise as never);
    const result = renderMutations();

    let done!: Promise<void>;
    act(() => {
      done = result.current.markViewed(1);
    });

    await waitFor(() => expect(cached(BELL_KEY).unread_count).toBe(2));
    expect(cached(SCREEN_KEY).unread_count).toBe(2);
    expect(cached(BELL_KEY).data[0].viewed_at).not.toBeNull();
    expect(cached(SCREEN_KEY).data[0].viewed_at).not.toBeNull();
    expect(cached(SCREEN_KEY).data[2].viewed_at).toBeNull();

    request.resolve();
    await act(() => done);
    expect(notificationsApi.viewInboxItem).toHaveBeenCalledWith(1);
  });

  it('lowers the unread count on pages that do not hold the entry', async () => {
    vi.mocked(notificationsApi.viewInboxItem).mockReturnValue(deferred().promise as never);
    const result = renderMutations();

    act(() => {
      void result.current.markViewed(3);
    });

    await waitFor(() => expect(cached(SCREEN_KEY).unread_count).toBe(2));
    expect(cached(BELL_KEY).unread_count).toBe(2);
    expect(cached(BELL_KEY).data.map((i) => i.id)).toEqual([1, 2]);
  });

  it('does not decrement for an entry already viewed', async () => {
    vi.mocked(notificationsApi.viewInboxItem).mockResolvedValue(undefined as never);
    const result = renderMutations();

    await act(() => result.current.markViewed(2));

    expect(cached(BELL_KEY).unread_count).toBe(3);
    expect(cached(BELL_KEY).data[1].viewed_at).toBe('2026-12-02T00:00:00Z');
  });

  it('rolls every page back when the request fails', async () => {
    const before = { bell: cached(BELL_KEY), screen: cached(SCREEN_KEY) };
    vi.mocked(notificationsApi.viewInboxItem).mockRejectedValue(
      Object.assign(new Error('Not Found'), { response: { status: 404 } }),
    );
    const result = renderMutations();

    await act(() => expect(result.current.markViewed(1)).rejects.toThrow('Not Found'));

    expect(cached(BELL_KEY)).toEqual(before.bell);
    expect(cached(SCREEN_KEY)).toEqual(before.screen);
  });

  it('marks everything viewed and zeroes the unread count', async () => {
    const request = deferred();
    vi.mocked(notificationsApi.viewAllInbox).mockReturnValue(request.promise as never);
    const result = renderMutations();

    let done!: Promise<void>;
    act(() => {
      done = result.current.markAllViewed();
    });

    await waitFor(() => expect(cached(SCREEN_KEY).unread_count).toBe(0));
    expect(cached(BELL_KEY).unread_count).toBe(0);
    for (const key of [BELL_KEY, SCREEN_KEY]) {
      expect(cached(key).data.every((entry) => entry.viewed_at !== null)).toBe(true);
    }
    // An entry viewed earlier keeps its own time.
    expect(cached(BELL_KEY).data[1].viewed_at).toBe('2026-12-02T00:00:00Z');

    request.resolve();
    await act(() => done);
  });

  it('invalidates every inbox page once settled', async () => {
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries');
    vi.mocked(notificationsApi.viewInboxItem).mockResolvedValue(undefined as never);
    vi.mocked(notificationsApi.viewAllInbox).mockRejectedValue(new Error('boom'));
    const result = renderMutations();

    await act(() => result.current.markViewed(1));
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: ['notificationInbox', 7],
    });

    invalidate.mockClear();
    await act(() => expect(result.current.markAllViewed()).rejects.toThrow('boom'));
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: ['notificationInbox', 7],
    });
  });
});
