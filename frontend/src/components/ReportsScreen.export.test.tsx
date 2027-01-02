import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import toast from 'react-hot-toast';
import * as XLSX from 'xlsx';
import ReportsScreen from './ReportsScreen';
import { reportsApi } from '@/lib/api/reports';
import { downloadBlob } from '@/utils/shareUtils';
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
vi.mock('@/hooks/assets/useAssets', () => ({
  useAssets: () => ({ isLoading: false }),
}));
vi.mock('@/hooks/reports/useReportHydration', () => ({
  useReportHydration: () => ({
    getAssetName: (_id: number | null, key: string | null) => key ?? 'Unknown',
    getLocationName: (_id: number | null, key: string | null) => key ?? 'Unknown',
    isHydrating: false,
  }),
}));
vi.mock('@/utils/shareUtils', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/utils/shareUtils')>()),
  downloadBlob: vi.fn(),
  canShareFiles: () => false,
  canShareFormat: () => false,
}));
vi.mock('react-hot-toast', () => ({
  default: { error: vi.fn(), success: vi.fn() },
}));

const NOW = new Date('2026-03-15T12:00:00Z');
const DAY_AGO = '2026-03-14T12:00:00.000Z';
const HOUR = 60 * 60 * 1000;

// The org holds 250 assets: more than one page of 10 on the screen, and more
// than one request of 200 for the export. A higher number was seen later.
// 1-50 are stale, 51-150 were seen 3 days ago, 151-250 were seen today.
const ALL: CurrentLocationItem[] = Array.from({ length: 250 }, (_, i) => {
  const n = i + 1;
  const ageHours = n <= 50 ? 10 * 24 : n <= 150 ? 3 * 24 : 1;
  return {
    asset_id: n,
    asset_external_key: `AST-${String(n).padStart(3, '0')}`,
    location_id: 1,
    location_external_key: 'DOCK-1',
    asset_last_seen: new Date(NOW.getTime() - ageHours * HOUR + n * 1000).toISOString(),
    asset_deleted_at: null,
    dwell_started_at: '2026-03-01T09:00:00Z',
    dwell_seconds: 60,
  };
});

// Serve the slice that was asked for, in the order that was asked for. The
// default order of the API is newest first.
function serveLocations(params: CurrentLocationsParams = {}) {
  const limit = params.limit ?? 50;
  const offset = params.offset ?? 0;
  const ordered = params.sort === 'asset_external_key' ? ALL : [...ALL].reverse();
  return Promise.resolve({
    data: {
      data: ordered.slice(offset, offset + limit),
      limit,
      offset,
      total_count: ALL.length,
    },
  }) as ReturnType<typeof reportsApi.listAssetLocations>;
}

function renderScreen() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  return render(<ReportsScreen />, { wrapper });
}

async function chooseFormat(label: string) {
  await waitFor(() => expect(screen.getByTestId('share-button')).toBeEnabled());
  fireEvent.click(screen.getByTestId('share-button'));
  fireEvent.click(await screen.findByText(label));
}

function readWorkbook(blob: Blob): Promise<XLSX.WorkBook> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(XLSX.read(reader.result, { type: 'array' }));
    reader.onerror = () => reject(reader.error);
    reader.readAsArrayBuffer(blob);
  });
}

// The text of a jsPDF file. jsPDF does not compress the page, and it puts a
// backslash before each parenthesis.
function readPdfText(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).replace(/\\/g, ''));
    reader.onerror = () => reject(reader.error);
    reader.readAsText(blob);
  });
}

// The number on a stat card: the element after its title.
const statCard = (title: string) =>
  Number(screen.getByText(title).nextElementSibling?.textContent);

describe('ReportsScreen Locations History export', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers({ toFake: ['Date'] });
    vi.setSystemTime(NOW);
    vi.mocked(reportsApi.listAssetLocations).mockImplementation(serveLocations);
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it('exports every matching row, and the Excel summary agrees with the stat cards', async () => {
    renderScreen();
    await chooseFormat('Excel');

    expect(await screen.findByText('250 assets ready')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^download$/i }));
    await waitFor(() => expect(downloadBlob).toHaveBeenCalledTimes(1));

    const workbook = await readWorkbook(vi.mocked(downloadBlob).mock.calls[0][0]);
    const rows = XLSX.utils.sheet_to_json<Record<string, string>>(
      workbook.Sheets['Locations History']
    );
    expect(rows).toHaveLength(ALL.length);
    // Newest first, as on the screen.
    expect(rows[0]['Asset Key']).toBe('AST-250');
    expect(rows[249]['Asset Key']).toBe('AST-001');

    const summary = Object.fromEntries(
      XLSX.utils
        .sheet_to_json<{ Metric: string; Value: number }>(workbook.Sheets['Summary'])
        .map((r) => [r.Metric, r.Value])
    );
    expect(summary['Total Assets']).toBe(250);
    expect(summary['Seen Today']).toBe(100);
    expect(summary['Stale (> 7 days)']).toBe(50);
    expect(summary['Total Assets']).toBe(statCard('Total Assets Tracked'));
    expect(summary['Seen Today']).toBe(statCard('Assets Seen Today'));
    expect(summary['Stale (> 7 days)']).toBe(statCard('Stale Assets (>7 days)'));
  });

  it('exports a PDF summary that agrees with the stat cards', async () => {
    renderScreen();
    await chooseFormat('PDF');

    expect(await screen.findByText('250 assets ready')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^download$/i }));
    await waitFor(() => expect(downloadBlob).toHaveBeenCalledTimes(1));

    const pdf = await readPdfText(vi.mocked(downloadBlob).mock.calls[0][0]);
    expect(pdf).toContain('Total Assets: 250');
    expect(pdf).toContain('Seen Today: 100');
    expect(pdf).toContain('Stale (> 7 days): 50');
    expect(statCard('Total Assets Tracked')).toBe(250);
    expect(statCard('Assets Seen Today')).toBe(100);
    expect(statCard('Stale Assets (>7 days)')).toBe(50);
  });

  it('fetches the export with the active time range, one instant for all pages', async () => {
    renderScreen();
    fireEvent.change(screen.getByDisplayValue('All Time'), { target: { value: 'today' } });
    await chooseFormat('CSV');
    await screen.findByText('250 assets ready');

    for (const offset of [0, 200]) {
      expect(reportsApi.listAssetLocations).toHaveBeenCalledWith({
        seen_after: DAY_AGO,
        sort: 'asset_external_key',
        limit: 200,
        offset,
      });
    }
  });

  it('shows an error and no export dialog when the rows cannot be fetched', async () => {
    vi.mocked(reportsApi.listAssetLocations).mockImplementation((params = {}) =>
      params.sort === 'asset_external_key'
        ? Promise.reject(new Error('boom'))
        : serveLocations(params)
    );
    renderScreen();
    await chooseFormat('PDF');

    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(screen.queryByRole('button', { name: /^download$/i })).not.toBeInTheDocument();
    expect(downloadBlob).not.toHaveBeenCalled();
  });
});
