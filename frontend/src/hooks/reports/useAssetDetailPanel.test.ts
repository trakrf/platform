import React, { type ReactNode } from 'react';
import { renderHook, waitFor } from '@testing-library/react';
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
