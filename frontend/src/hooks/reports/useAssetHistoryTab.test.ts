import React, { type ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { useAssetHistoryTab } from './useAssetHistoryTab';
import { reportsApi } from '@/lib/api/reports';

vi.mock('@/lib/api/reports');
vi.mock('@/stores/orgStore', () => ({
  useOrgStore: vi.fn((selector) => {
    const state = { currentOrg: { id: 1, name: 'Test Org' } };
    return selector ? selector(state) : state;
  }),
}));

// A loop never settles, so the hook is stopped by a throw and not by a timeout.
const RENDER_LIMIT = 100;

function renderTab() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let renders = 0;
  const view = renderHook(
    () => {
      if (++renders > RENDER_LIMIT) throw new Error(`render loop: over ${RENDER_LIMIT} renders`);
      return useAssetHistoryTab();
    },
    {
      wrapper: ({ children }: { children: ReactNode }) =>
        React.createElement(QueryClientProvider, { client: queryClient }, children),
    }
  );
  return { ...view, queryClient };
}

const settle = () => act(() => new Promise<void>((resolve) => setTimeout(resolve, 50)));

const serveStay = (assetId: number) =>
  Promise.resolve({
    data: {
      data: [
        {
          event_observed_at: '2026-03-10T10:00:00Z',
          location_id: assetId,
          location_external_key: `LOC-${assetId}`,
          duration_seconds: 60,
        },
      ],
      limit: 20,
      offset: 0,
      total_count: 1,
    },
  }) as ReturnType<typeof reportsApi.listAssetHistory>;

describe('useAssetHistoryTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(reportsApi.listAssetLocations).mockResolvedValue({
      data: { data: [], limit: 200, offset: 0, total_count: 0 },
    } as unknown as Awaited<ReturnType<typeof reportsApi.listAssetLocations>>);
    vi.mocked(reportsApi.listAssetHistory).mockImplementation(serveStay);
  });

  it('settles while no asset is selected', async () => {
    const { result } = renderTab();
    await settle();
    expect(result.current.timelineData).toEqual([]);
  });

  it('settles while the history of the selected asset loads', async () => {
    vi.mocked(reportsApi.listAssetHistory).mockReturnValue(new Promise(() => {}));
    const { result } = renderTab();
    act(() => result.current.setSelectedAssetId(42));
    await settle();
    expect(result.current.isLoadingTimeline).toBe(true);
  });

  it('shows the timeline again when an asset is selected a second time', async () => {
    const { result } = renderTab();
    for (const id of [42, 43, 42]) {
      act(() => result.current.setSelectedAssetId(id));
      await waitFor(() =>
        expect(result.current.timelineData.map((r) => r.location_id)).toEqual([id])
      );
    }
  });

  it('replaces a loaded page when it refetches, and does not add it again', async () => {
    let duration = 60;
    vi.mocked(reportsApi.listAssetHistory).mockImplementation((_id, params) => {
      const offset = params?.offset ?? 0;
      return Promise.resolve({
        data: {
          data: Array.from({ length: 20 }, (_, i) => ({
            event_observed_at: '2026-03-10T10:00:00Z',
            location_id: offset + i,
            location_external_key: `LOC-${offset + i}`,
            duration_seconds: duration,
          })),
          limit: 20,
          offset,
          total_count: 40,
        },
      }) as ReturnType<typeof reportsApi.listAssetHistory>;
    });
    const { result, queryClient } = renderTab();
    act(() => result.current.setSelectedAssetId(42));
    await waitFor(() => expect(result.current.timelineData).toHaveLength(20));
    act(() => result.current.handleLoadMore());
    await waitFor(() => expect(result.current.timelineData).toHaveLength(40));

    duration = 90;
    await act(() => queryClient.invalidateQueries());
    await waitFor(() => expect(result.current.timelineData.at(-1)?.duration_seconds).toBe(90));
    expect(result.current.timelineData.map((r) => r.location_id)).toEqual(
      Array.from({ length: 40 }, (_, i) => i)
    );
  });
});
