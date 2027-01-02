import React, { type ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { useReportsFilters } from './useReportsFilters';
import { reportsApi } from '@/lib/api/reports';
import type { CurrentLocationItem, CurrentLocationsParams } from '@/types/reports';

vi.mock('@/lib/api/reports');
vi.mock('@/stores/orgStore', () => ({
  useOrgStore: vi.fn((selector) => {
    const state = { currentOrg: { id: 1, name: 'Test Org' } };
    return selector ? selector(state) : state;
  }),
}));
vi.mock('@/hooks/locations/useLocations', () => ({
  useLocations: () => ({ locations: [], isLoading: false }),
}));

const NOW = new Date('2026-03-15T12:00:00Z');
const DAY_AGO = '2026-03-14T12:00:00.000Z';
// The org holds more matching assets than one page of 10.
const MATCHING = 25;

const row = (id: number): CurrentLocationItem => ({
  asset_id: id,
  asset_external_key: `AST-${id}`,
  location_id: 1,
  location_external_key: 'DOCK-1',
  asset_last_seen: '2026-03-15T11:00:00Z',
  asset_deleted_at: null,
  dwell_started_at: '2026-03-15T09:00:00Z',
  dwell_seconds: 7200,
});

function servePage(params: CurrentLocationsParams = {}) {
  const limit = params.limit ?? 50;
  const offset = params.offset ?? 0;
  const count = Math.max(0, Math.min(limit, MATCHING - offset));
  const data = Array.from({ length: count }, (_, i) => row(offset + i + 1));
  return Promise.resolve({
    data: { data, limit, offset, total_count: MATCHING },
  }) as ReturnType<typeof reportsApi.listAssetLocations>;
}

const createWrapper = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return function Wrapper({ children }: { children: ReactNode }) {
    return React.createElement(QueryClientProvider, { client: queryClient }, children);
  };
};

describe('useReportsFilters time range', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(NOW);
    vi.mocked(reportsApi.listAssetLocations).mockImplementation(servePage);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('sends the time range to the server and returns the server total', async () => {
    const { result, rerender } = renderHook(
      () => useReportsFilters({ pageSize: 10, currentPage: 2 }),
      { wrapper: createWrapper() }
    );
    act(() => result.current.setSelectedTimeRange('today'));

    await waitFor(() =>
      expect(reportsApi.listAssetLocations).toHaveBeenCalledWith({
        limit: 10,
        offset: 10,
        seen_after: DAY_AGO,
      })
    );
    await waitFor(() => expect(result.current.isLoading).toBe(false));

    // The server filtered and paged: the page is whole, and the pager total is
    // the count of matching assets, not the count of the unfiltered list.
    expect(result.current.filteredData).toHaveLength(10);
    expect(result.current.totalCount).toBe(MATCHING);

    // The clock moves between renders. The query key holds the range name, not
    // a timestamp, so a render does not start a new request.
    const calls = vi.mocked(reportsApi.listAssetLocations).mock.calls.length;
    vi.setSystemTime(new Date(NOW.getTime() + 5000));
    rerender();
    rerender();
    expect(reportsApi.listAssetLocations).toHaveBeenCalledTimes(calls);
  });

  it('sends no bound for "all"', async () => {
    const { result } = renderHook(
      () => useReportsFilters({ pageSize: 10, currentPage: 1 }),
      { wrapper: createWrapper() }
    );
    await waitFor(() => expect(result.current.isLoading).toBe(false));

    const [params] = vi.mocked(reportsApi.listAssetLocations).mock.calls[0];
    expect(params).not.toHaveProperty('seen_after');
    expect(params).not.toHaveProperty('seen_before');
  });
});
