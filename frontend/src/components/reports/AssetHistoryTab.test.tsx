import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import toast from 'react-hot-toast';
import { AssetHistoryTab } from './AssetHistoryTab';
import { reportsApi } from '@/lib/api/reports';
import { generateAssetHistoryCSV } from '@/utils/export';
import type { AssetHistoryParams } from '@/types/reports';

vi.mock('@/lib/api/reports');
// The tab state is given, not the real useAssetHistoryTab: the real hook
// renders again without end while no asset is selected (its accumulate effect
// gets a new empty array on each render), so a test cannot mount it.
vi.mock('@/hooks/reports', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/hooks/reports')>()),
  useAssetHistoryTab: () => tabState,
}));
vi.mock('@/hooks/reports/useReportHydration', () => ({
  useReportHydration: () => ({
    getAssetName: () => 'Forklift 7',
    getLocationName: (_id: number | null, key: string | null) => key ?? 'Unknown',
    isHydrating: false,
  }),
}));
vi.mock('@/utils/export', () => {
  const result = () => ({ blob: new Blob(['x']), filename: 'history', mimeType: 'text/csv' });
  return {
    generateAssetHistoryCSV: vi.fn(result),
    generateAssetHistoryExcel: vi.fn(result),
    generateAssetHistoryPDF: vi.fn(result),
  };
});
vi.mock('@/utils/shareUtils', () => ({
  downloadBlob: vi.fn(),
  shareFile: vi.fn(),
  canShareFiles: () => false,
  canShareFormat: () => false,
}));
vi.mock('react-hot-toast', () => ({
  default: { error: vi.fn(), success: vi.fn() },
}));

const FROM = '2026-02-13T00:00:00.000Z';
const TO = '2026-03-15T23:59:59.000Z';
// The asset has more stays than the timeline has loaded (20) and than one
// request of the export holds (200).
const TOTAL = 250;

const rows = (n: number, start: number) =>
  Array.from({ length: n }, (_, i) => ({
    event_observed_at: '2026-03-10T10:00:00Z',
    location_id: start + i,
    location_external_key: `LOC-${start + i}`,
    duration_seconds: 60,
  }));

function serveHistory(_assetId: number, params: AssetHistoryParams = {}) {
  const limit = params.limit ?? 20;
  const offset = params.offset ?? 0;
  const count = Math.max(0, Math.min(limit, TOTAL - offset));
  return Promise.resolve({
    data: { data: rows(count, offset), limit, offset, total_count: TOTAL },
  }) as ReturnType<typeof reportsApi.listAssetHistory>;
}

const forklift = { id: 42, name: 'Forklift 7', identifier: 'FL-007' };
const pallet = { id: 43, name: 'Pallet 9', identifier: 'PL-009' };
const tabState = {
  selectedAssetId: 42,
  setSelectedAssetId: vi.fn(),
  assetOptions: [forklift],
  isLoadingAssets: false,
  fromDate: '2026-02-13',
  toDate: '2026-03-15',
  setFromDate: vi.fn(),
  setToDate: vi.fn(),
  fromISO: FROM,
  toISO: TO,
  timelineData: rows(20, 0),
  isLoadingTimeline: false,
  hasMore: true,
  isLoadingMore: false,
  handleLoadMore: vi.fn(),
  stats: null,
  selectedAsset: forklift,
};

function renderTab() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  return render(<AssetHistoryTab />, { wrapper });
}

async function chooseFormat(label: string) {
  fireEvent.click(screen.getByTestId('share-button'));
  fireEvent.click(await screen.findByText(label));
}

describe('AssetHistoryTab export', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    Object.assign(tabState, { selectedAssetId: forklift.id, selectedAsset: forklift });
    vi.mocked(reportsApi.listAssetHistory).mockImplementation(serveHistory);
  });

  afterEach(cleanup);

  it('exports every stay in the date range, not the loaded pages', async () => {
    renderTab();
    await chooseFormat('CSV');
    expect(await screen.findByText(`${TOTAL} movements ready`)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^download$/i }));

    for (const offset of [0, 200]) {
      expect(reportsApi.listAssetHistory).toHaveBeenCalledWith(42, {
        from: FROM,
        to: TO,
        limit: 200,
        offset,
      });
    }
    expect(generateAssetHistoryCSV).toHaveBeenCalledTimes(1);
    expect(vi.mocked(generateAssetHistoryCSV).mock.calls[0][0]).toHaveLength(TOTAL);
  });

  it('labels the export with the asset of the click when the selection changes during the fetch', async () => {
    let finishFetch = () => {};
    vi.mocked(reportsApi.listAssetHistory).mockReturnValue(
      new Promise((resolve) => {
        finishFetch = () =>
          resolve({ data: { data: rows(3, 0), limit: 200, offset: 0, total_count: 3 } });
      }) as ReturnType<typeof reportsApi.listAssetHistory>
    );
    const { rerender } = renderTab();
    await chooseFormat('CSV');
    await waitFor(() => expect(reportsApi.listAssetHistory).toHaveBeenCalledTimes(1));

    // The user selects another asset before the fetch ends.
    Object.assign(tabState, { selectedAssetId: pallet.id, selectedAsset: pallet });
    rerender(<AssetHistoryTab />);
    finishFetch();

    expect(await screen.findByText('3 movements ready')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^download$/i }));

    expect(vi.mocked(reportsApi.listAssetHistory).mock.calls[0][0]).toBe(forklift.id);
    expect(vi.mocked(generateAssetHistoryCSV).mock.calls[0][1]).toMatchObject({
      assetName: 'Forklift 7',
      assetKey: 'FL-007',
    });
  });

  it('shows an error and no export dialog when the history cannot be fetched', async () => {
    vi.mocked(reportsApi.listAssetHistory).mockRejectedValue(new Error('boom'));
    renderTab();
    await chooseFormat('CSV');

    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(screen.queryByRole('button', { name: /^download$/i })).not.toBeInTheDocument();
    expect(generateAssetHistoryCSV).not.toHaveBeenCalled();
  });
});
