import React, { type ReactNode } from 'react';
import { renderHook, act, cleanup, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { useInboxFeed } from './useInboxFeed';
import { openInboxStream, type InboxStreamHandle } from '@/lib/api/notifications/inboxStream';
import { refreshSession } from '@/lib/api/client';
import { useOrgStore } from '@/stores/orgStore';
import { useAuthStore } from '@/stores/authStore';

// Stub only the transport and the token refresh; the hook's lifecycle is real.
vi.mock('@/lib/api/notifications/inboxStream', () => ({
  openInboxStream: vi.fn(),
}));
vi.mock('@/lib/api/client', async (importActual) => {
  const actual = await importActual<typeof import('@/lib/api/client')>();
  return { ...actual, refreshSession: vi.fn() };
});

type StreamOpts = Parameters<typeof openInboxStream>[0];

interface OpenedStream {
  opts: StreamOpts;
  handle: InboxStreamHandle & { close: ReturnType<typeof vi.fn> };
}

let tokenSerial = 0;
const jwt = (org: number) =>
  `h.${btoa(JSON.stringify({ user_id: 1, current_org_id: org, n: ++tokenSerial }))}.s`;

// The org the server scopes the stream by.
function setTokenOrg(id: number | null) {
  useAuthStore.setState({ token: id === null ? null : jwt(id) });
}

// The profile's org, which the stream does not follow.
function setActiveOrg(id: number | null) {
  useOrgStore.setState({
    currentOrg: id === null ? null : ({ id, name: `Org ${id}`, role: 'admin' } as never),
  });
}

function setVisibility(state: DocumentVisibilityState) {
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => state,
  });
  document.dispatchEvent(new Event('visibilitychange'));
}

describe('useInboxFeed', () => {
  let opened: OpenedStream[];
  let queryClient: QueryClient;
  let invalidate: ReturnType<typeof vi.spyOn>;

  const render = (enabled = true) =>
    renderHook(({ on }) => useInboxFeed({ enabled: on }), {
      initialProps: { on: enabled },
      wrapper: ({ children }: { children: ReactNode }) =>
        React.createElement(QueryClientProvider, { client: queryClient }, children),
    });

  beforeEach(() => {
    vi.clearAllMocks();
    opened = [];
    vi.mocked(openInboxStream).mockImplementation((opts) => {
      const handle = { close: vi.fn() };
      opened.push({ opts, handle });
      return handle;
    });
    queryClient = new QueryClient();
    invalidate = vi.spyOn(queryClient, 'invalidateQueries').mockResolvedValue();
    setActiveOrg(1);
    setTokenOrg(1);
  });

  afterEach(() => {
    cleanup();
    setVisibility('visible');
  });

  it('opens one stream and goes live on open, refetching the inbox once', () => {
    const { result } = render();
    expect(opened).toHaveLength(1);
    expect(result.current.live).toBe(false);

    act(() => opened[0].opts.onOpen());
    expect(result.current.live).toBe(true);
    expect(invalidate).toHaveBeenCalledTimes(1);
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: ['notificationInbox'],
    });
  });

  it('refetches once per batch of events', () => {
    render();
    act(() => opened[0].opts.onEvents([{ type: 'created' }, { type: 'viewed' }]));
    act(() => opened[0].opts.onEvents([{ type: 'created' }]));
    expect(invalidate).toHaveBeenCalledTimes(2);
  });

  it('drops live when the stream goes down', () => {
    const { result } = render();
    act(() => opened[0].opts.onOpen());
    act(() => opened[0].opts.onDown(new Error('reset')));
    expect(result.current.live).toBe(false);
    expect(opened).toHaveLength(1);
  });

  it("reopens when the token's org changes, even with the profile's org unchanged", () => {
    render();
    act(() => setTokenOrg(2));
    expect(opened[0].handle.close).toHaveBeenCalledTimes(1);
    expect(opened).toHaveLength(2);
    expect(useOrgStore.getState().currentOrg?.id).toBe(1);
  });

  it("keeps the stream across a token refresh in the same org and a profile org change", () => {
    render();
    act(() => setTokenOrg(1));
    act(() => setActiveOrg(2));
    expect(opened).toHaveLength(1);
    expect(opened[0].handle.close).not.toHaveBeenCalled();
  });

  it('opens nothing while disabled or without an org in the token', () => {
    const { rerender } = render(false);
    expect(opened).toHaveLength(0);

    act(() => setTokenOrg(0));
    rerender({ on: true });
    expect(opened).toHaveLength(0);

    act(() => setTokenOrg(null));
    expect(opened).toHaveLength(0);
  });

  it('restarts a first load in flight when a hint arrives, so its answer is not stale', async () => {
    invalidate.mockRestore();
    let release!: (value: string) => void;
    const queryFn = vi
      .fn<() => Promise<string>>()
      .mockImplementationOnce(() => new Promise((resolve) => (release = resolve)))
      .mockResolvedValue('fresh');
    const { result } = renderHook(
      () => {
        useInboxFeed({ enabled: true });
        return useQuery({ queryKey: ['notificationInbox', 1, { page: 1 }], queryFn });
      },
      {
        wrapper: ({ children }: { children: ReactNode }) =>
          React.createElement(QueryClientProvider, { client: queryClient }, children),
      },
    );
    await waitFor(() => expect(queryFn).toHaveBeenCalledTimes(1));

    // The alert lands after the server read the inbox for the first load.
    act(() => opened[0].opts.onEvents([{ type: 'created' }]));
    act(() => release('stale'));

    await waitFor(() => expect(result.current.data).toBe('fresh'));
    expect(queryFn).toHaveBeenCalledTimes(2);
  });

  it('stays closed after an eviction until the window is visible again, then reopens once', () => {
    const { result } = render();
    act(() => opened[0].opts.onOpen());
    act(() => opened[0].opts.onEvicted());
    expect(result.current.live).toBe(false);

    act(() => setVisibility('hidden'));
    expect(opened).toHaveLength(1);

    act(() => setVisibility('visible'));
    expect(opened).toHaveLength(2);
    expect(opened[0].handle.close).toHaveBeenCalledTimes(1);

    // The listener went with the reopen: further changes open nothing.
    act(() => setVisibility('hidden'));
    act(() => setVisibility('visible'));
    expect(opened).toHaveLength(2);
  });

  describe('evicted while visible', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it('reopens after one poll interval', () => {
      render();
      act(() => opened[0].opts.onEvicted());
      act(() => vi.advanceTimersByTime(14_999));
      expect(opened).toHaveLength(1);
      act(() => vi.advanceTimersByTime(1));
      expect(opened).toHaveLength(2);
    });

    it('waits to be shown instead once hidden', () => {
      render();
      act(() => opened[0].opts.onEvicted());
      act(() => setVisibility('hidden'));
      act(() => vi.advanceTimersByTime(60_000));
      expect(opened).toHaveLength(1);
      act(() => setVisibility('visible'));
      expect(opened).toHaveLength(2);
    });

    it('cancels the retry on unmount', () => {
      const { unmount } = render();
      act(() => opened[0].opts.onEvicted());
      unmount();
      act(() => vi.advanceTimersByTime(60_000));
      expect(opened).toHaveLength(1);
    });
  });

  it('removes the eviction listener and closes the stream on unmount', () => {
    const remove = vi.spyOn(document, 'removeEventListener');
    const { unmount } = render();
    act(() => opened[0].opts.onEvicted());

    unmount();
    expect(opened[0].handle.close).toHaveBeenCalledTimes(1);
    expect(remove).toHaveBeenCalledWith('visibilitychange', expect.any(Function));

    act(() => setVisibility('visible'));
    expect(opened).toHaveLength(1);
    remove.mockRestore();
  });

  it('reports a failed token refresh as false and a good one as true', async () => {
    render();
    vi.mocked(refreshSession).mockRejectedValueOnce(new Error('refresh failed'));
    await expect(opened[0].opts.onUnauthorized()).resolves.toBe(false);

    vi.mocked(refreshSession).mockResolvedValueOnce(true);
    await expect(opened[0].opts.onUnauthorized()).resolves.toBe(true);
  });
});
