import React, { type ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { it, expect, vi } from 'vitest';
import { useAssetDetailPanel } from './useAssetDetailPanel';
import { reportsApi } from '@/lib/api/reports';
import type { CurrentLocationItem } from '@/types/reports';

vi.mock('@/lib/api/reports');
vi.mock('@/stores/orgStore', () => ({
  useOrgStore: vi.fn((selector) => {
    const state = { currentOrg: { id: 1, name: 'Test Org' } };
    return selector ? selector(state) : state;
  }),
}));

const asset = { asset_id: 42, asset_external_key: 'FL-007' } as CurrentLocationItem;
const stay = {
  event_observed_at: '2026-03-10T10:00:00Z',
  location_id: 1,
  location_external_key: 'DOCK-1',
  duration_seconds: 60,
};

it('shows the timeline again when the same asset is opened a second time', async () => {
  vi.mocked(reportsApi.listAssetHistory).mockResolvedValue({
    data: { data: [stay], limit: 20, offset: 0, total_count: 1 },
  } as Awaited<ReturnType<typeof reportsApi.listAssetHistory>>);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { result, rerender } = renderHook(
    (props: { asset: CurrentLocationItem | null }) =>
      useAssetDetailPanel({ ...props, onClose: () => {} }),
    {
      initialProps: { asset } as { asset: CurrentLocationItem | null },
      wrapper: ({ children }: { children: ReactNode }) =>
        React.createElement(QueryClientProvider, { client: queryClient }, children),
    }
  );
  await waitFor(() => expect(result.current.timelineData).toEqual([stay]));

  rerender({ asset: null });
  await waitFor(() => expect(result.current.timelineData).toEqual([]));
  rerender({ asset });
  await waitFor(() => expect(result.current.timelineData).toEqual([stay]));
});

it('replaces a loaded page when it refetches, and does not add it again', async () => {
  let duration = 60;
  vi.mocked(reportsApi.listAssetHistory).mockImplementation((_id, params) => {
    const offset = params?.offset ?? 0;
    return Promise.resolve({
      data: {
        data: Array.from({ length: 20 }, (_, i) => ({
          ...stay,
          location_id: offset + i,
          duration_seconds: duration,
        })),
        limit: 20,
        offset,
        total_count: 40,
      },
    }) as ReturnType<typeof reportsApi.listAssetHistory>;
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { result } = renderHook(() => useAssetDetailPanel({ asset, onClose: () => {} }), {
    wrapper: ({ children }: { children: ReactNode }) =>
      React.createElement(QueryClientProvider, { client: queryClient }, children),
  });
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
