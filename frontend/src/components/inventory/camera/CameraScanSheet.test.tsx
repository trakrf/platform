import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { TagInfo } from '@/stores/tagStore';
import { useAuthStore } from '@/stores/authStore';
import { CameraScanSheet, type CameraScanSheetProps } from './CameraScanSheet';

const tag = (i: number, extra: Partial<TagInfo> = {}): TagInfo => ({
  epc: `CODE-${i}`,
  displayEpc: `CODE-${i}`,
  count: 1,
  timestamp: 1000 + i,
  source: 'barcode',
  assetId: null,
  assetName: null,
  ...extra,
});

const stats = (extra: Partial<CameraScanSheetProps['stats']> = {}) => ({
  totalScanned: 0, saveable: 0, found: 0, missing: 0, hasReconciliation: false, ...extra,
});

function props(extra: Partial<CameraScanSheetProps> = {}): CameraScanSheetProps {
  const tags = extra.filteredTags ?? [];
  return {
    filteredTags: tags,
    paginatedTags: tags,
    hasReconciliation: false,
    stats: stats({ totalScanned: tags.length }),
    statusFilters: new Set(),
    onClearFilters: vi.fn(),
    searchTerm: '',
    onSearchChange: vi.fn(),
    currentPage: 1,
    totalPages: 1,
    onPrevious: vi.fn(),
    onNext: vi.fn(),
    error: null,
    location: {
      detectedLocation: null, detectionMethod: null, selectedLocationId: null,
      onLocationChange: vi.fn(), locations: [], isAuthenticated: true,
    },
    menu: {
      onUploadCSV: vi.fn(), isProcessingCSV: false, onShareFormatSelect: vi.fn(), hasItems: tags.length > 0,
      onOpenSettings: vi.fn(), onClearInventory: vi.fn(), showClearPulse: false, onClearPulseEnd: vi.fn(),
    },
    save: { onSave: vi.fn(), isSaveDisabled: false, isSaving: false, saveableCount: 0, saveTitle: 'Save' },
    ...extra,
  };
}

const show = (p: CameraScanSheetProps) =>
  render(<QueryClientProvider client={new QueryClient()}><CameraScanSheet {...p} /></QueryClientProvider>);

beforeEach(() => useAuthStore.setState({ isAuthenticated: true, isResumingSession: false }));
afterEach(cleanup);

describe('CameraScanSheet', () => {
  it('counts the reads', () => {
    const tags = [tag(1), tag(2), tag(3)];
    show(props({ tags, filteredTags: tags, paginatedTags: tags, stats: stats({ totalScanned: 3 }) }));
    expect(screen.getByText('3 scanned')).toBeInTheDocument();
  });

  it('with a CSV, says how many of it were found, with the bar', () => {
    show(props({ hasReconciliation: true, stats: stats({ found: 2, missing: 3, hasReconciliation: true }) }));
    expect(screen.getByText('2 of 5 found')).toBeInTheDocument();
    expect(screen.getByRole('progressbar')).toBeInTheDocument();
  });

  it('the ⋯ menu has the list actions but not Mute', () => {
    const tags = [tag(1)];
    show(props({ filteredTags: tags }));
    fireEvent.click(screen.getByTestId('scan-more-menu'));
    for (const name of ['Reconcile with a CSV', 'Share as CSV', 'Scan settings', 'Clear the list']) {
      expect(screen.getByRole('menuitem', { name })).toBeInTheDocument();
    }
    expect(screen.queryByRole('menuitem', { name: 'Mute sound' })).not.toBeInTheDocument();
  });

  it('the menu can scroll when it opens downward too, for a short landscape screen', () => {
    show(props());
    fireEvent.click(screen.getByRole('button', { name: 'Show more of the list' }));
    fireEvent.click(screen.getByTestId('scan-more-menu'));
    expect(screen.getByRole('menu')).toHaveClass('overflow-y-auto');
  });

  it('Save shows how many assets it writes', () => {
    show(props({ save: { onSave: vi.fn(), isSaveDisabled: false, isSaving: false, saveableCount: 2, saveTitle: 'Save 2 assets' } }));
    expect(screen.getByRole('button', { name: /Save 2/ })).toBeInTheDocument();
  });

  it('a saved tile filter shows, and Show all clears it', () => {
    const onClearFilters = vi.fn();
    show(props({ statusFilters: new Set(['Found']), onClearFilters }));
    expect(screen.getByText('Filtered')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
    expect(onClearFilters).toHaveBeenCalled();
  });

  it('search shows only full, or while a search is set', () => {
    show(props());
    expect(screen.queryByPlaceholderText('Search items...')).not.toBeInTheDocument();
    cleanup();
    show(props({ searchTerm: 'x' }));
    expect(screen.getByPlaceholderText('Search items...')).toHaveValue('x');
  });

  it('says nothing has been read yet, in one line', () => {
    show(props());
    expect(screen.getByText('Barcodes read by the camera will appear here')).toBeInTheDocument();
  });

  it('a location barcode alone is not "no items match your filters"', () => {
    show(props({ filteredTags: [], paginatedTags: [] }));
    expect(screen.getByText('Barcodes read by the camera will appear here')).toBeInTheDocument();
  });

  it('says when the filters hide every read', () => {
    show(props({ filteredTags: [], paginatedTags: [], statusFilters: new Set(['Found']) }));
    expect(screen.getByText('No items match your filters')).toBeInTheDocument();
  });

  it('a long list shows one page with a pager', () => {
    const many = Array.from({ length: 120 }, (_, i) => tag(i));
    show(props({ tags: many, filteredTags: many, paginatedTags: many.slice(0, 25), totalPages: 5 }));
    expect(screen.getAllByTestId(/^tag-/)).toHaveLength(25);
    expect(screen.getByText('1/5')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Next page' })).toBeInTheDocument();
  });
});
