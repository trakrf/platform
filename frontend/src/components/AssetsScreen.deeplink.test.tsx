import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, act } from '@testing-library/react';
import toast from 'react-hot-toast';
import AssetsScreen from './AssetsScreen';
import { useAssets, useAsset, useAssetMutations } from '@/hooks/assets';
import { useAssetStore } from '@/stores';
import type { Asset } from '@/types/assets';

vi.mock('@/hooks/assets');
vi.mock('@/stores');
vi.mock('@/hooks/reports', () => ({ useAssetLocations: () => ({ byAssetId: new Map() }) }));
vi.mock('@/hooks/useExport', () => ({
  useExport: () => ({ isModalOpen: false, selectedFormat: null, openExport: vi.fn(), closeExport: vi.fn() }),
}));
vi.mock('@/components/entitlement', () => ({ GatedFab: () => null, PaidGate: () => null }));
vi.mock('@/components/assets/AssetStats', () => ({ AssetStats: () => null }));
vi.mock('@/components/assets/AssetSearchSort', () => ({ AssetSearchSort: () => null }));
vi.mock('@/components/assets/AssetCard', () => ({ AssetCard: () => null }));
vi.mock('@/components/assets/AssetFormModal', () => ({ AssetFormModal: () => null }));
vi.mock('@/components/assets/BulkUploadModal', () => ({ BulkUploadModal: () => null }));
vi.mock('@/components/shared/GlobalUploadAlert', () => ({ GlobalUploadAlert: () => null }));
vi.mock('@/components/ShareButton', () => ({
  ShareButton: ({ disabled }: { disabled?: boolean }) => (
    <button type="button" disabled={disabled}>
      Share
    </button>
  ),
}));
vi.mock('@/components/export', () => ({ ExportModal: () => null }));
vi.mock('@/components/assets/AssetTable', () => ({
  AssetTable: ({ assets, onAssetClick }: { assets: Asset[]; onAssetClick: (a: Asset) => void }) => (
    <ul>
      {assets.map((a) => (
        <li key={a.id}>
          <button type="button" onClick={() => onAssetClick(a)}>
            row {a.external_key}
          </button>
        </li>
      ))}
    </ul>
  ),
}));
vi.mock('@/components/assets/AssetDetailsModal', () => ({
  AssetDetailsModal: ({ asset, isOpen, onClose }: { asset: Asset | null; isOpen: boolean; onClose: () => void }) =>
    isOpen && asset ? (
      <div role="dialog" aria-label="Asset Details">
        <span>details {asset.external_key}</span>
        <button type="button" onClick={onClose}>
          Close
        </button>
      </div>
    ) : null,
}));

const makeAsset = (id: number, external_key: string): Asset => ({
  id,
  org_id: 1,
  external_key,
  name: external_key,
  type: 'device',
  description: '',
  valid_from: '2024-01-01T00:00:00Z',
  valid_to: null,
  metadata: {},
  is_active: true,
  created_at: '2024-01-01T00:00:00Z',
  updated_at: '2024-01-01T00:00:00Z',
  deleted_at: null,
});

const listed = makeAsset(1, 'LAP-001');
const linked = makeAsset(5, 'LAP-005');
const known = [listed, linked];
// An id whose request is still in flight: no asset and no error yet.
const LOADING_ID = 7;

describe('AssetsScreen asset deep link', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(useAssets).mockReturnValue({ isLoading: false } as unknown as ReturnType<typeof useAssets>);
    vi.mocked(useAssetMutations).mockReturnValue({ delete: vi.fn() } as unknown as ReturnType<typeof useAssetMutations>);
    vi.mocked(useAsset).mockImplementation((id: number | null) => {
      const asset = id === null ? null : known.find((a) => a.id === id) ?? null;
      return {
        asset,
        isLoading: id === LOADING_ID,
        error:
          id !== null && id !== LOADING_ID && !asset
            ? id === 500
              ? new Error('Network Error')
              : Object.assign(new Error('Request failed with status code 404'), { response: { status: 404 } })
            : null,
        refetch: vi.fn(),
      } as unknown as ReturnType<typeof useAsset>;
    });

    const store = {
      cache: { byId: new Map([[listed.id, listed]]), lastFetched: 1 },
      filters: { is_active: 'all', search: '' },
      sort: { field: 'external_key', direction: 'asc' },
      setFilters: vi.fn(),
      getFilteredAssets: () => [listed],
    };
    const useStore = vi.mocked(useAssetStore) as unknown as {
      mockImplementation: (fn: (selector: (s: typeof store) => unknown) => unknown) => void;
      getState: () => typeof store;
    };
    useStore.mockImplementation((selector) => selector(store));
    useStore.getState = () => store;
  });

  afterEach(() => {
    cleanup();
    // The toast spies wrap react-hot-toast's shared module object, which
    // outlives this file in the single test fork; leave it as it was found.
    vi.restoreAllMocks();
    window.history.replaceState(null, '', '#');
  });

  it('opens the details dialog for the asset named in #assets?id=', () => {
    window.history.replaceState(null, '', '#assets?id=5');
    render(<AssetsScreen />);

    expect(useAsset).toHaveBeenLastCalledWith(5, { addToStore: false });
    expect(screen.getByRole('dialog', { name: 'Asset Details' })).toHaveTextContent('details LAP-005');
  });

  it('opens the dialog when the hash changes while the screen is shown', () => {
    window.history.replaceState(null, '', '#assets');
    render(<AssetsScreen />);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    act(() => {
      window.history.replaceState(null, '', '#assets?id=5');
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });

    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-005');
  });

  it('clears the id from the URL on close, staying on #assets', () => {
    window.history.replaceState(null, '', '#assets?id=5');
    render(<AssetsScreen />);

    fireEvent.click(screen.getByRole('button', { name: 'Close' }));

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(window.location.hash).toBe('#assets');
    expect(useAsset).toHaveBeenLastCalledWith(null, { addToStore: false });
  });

  it('shows one "Asset not found" toast and no dialog for an unknown id', () => {
    const toastError = vi.spyOn(toast, 'error');
    window.history.replaceState(null, '', '#assets?id=999');
    render(<AssetsScreen />);

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(toastError).toHaveBeenCalledTimes(1);
    expect(toastError).toHaveBeenCalledWith('Asset not found', expect.anything());
    expect(window.location.hash).toBe('#assets');
  });

  it('keeps the link and shows the error when loading fails for another reason', () => {
    const toastError = vi.spyOn(toast, 'error');
    window.history.replaceState(null, '', '#assets?id=500');
    render(<AssetsScreen />);

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(toastError).toHaveBeenCalledTimes(1);
    expect(toastError).toHaveBeenCalledWith('Network Error', expect.anything());
    expect(window.location.hash).toBe('#assets?id=500');
  });

  it('closes a linked dialog when the link is left, as with Back', () => {
    window.history.replaceState(null, '', '#assets?id=5');
    render(<AssetsScreen />);
    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-005');

    act(() => {
      window.history.replaceState(null, '', '#assets');
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('keeps a dialog opened from the list when an unrelated hashchange fires', () => {
    window.history.replaceState(null, '', '#assets');
    render(<AssetsScreen />);
    fireEvent.click(screen.getByRole('button', { name: 'row LAP-001' }));

    act(() => {
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });

    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-001');
  });

  it('opens the dialog for an asset clicked in the list, as before', () => {
    window.history.replaceState(null, '', '#assets');
    render(<AssetsScreen />);

    fireEvent.click(screen.getByRole('button', { name: 'row LAP-001' }));
    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-001');

    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(window.location.hash).toBe('#assets');
  });

  function goTo(hash: string) {
    act(() => {
      window.history.replaceState(null, '', hash);
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });
  }

  it('closes the previous linked dialog when the link moves to a missing asset', () => {
    const toastError = vi.spyOn(toast, 'error');
    window.history.replaceState(null, '', '#assets?id=5');
    render(<AssetsScreen />);
    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-005');

    goTo('#assets?id=999');

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(toastError).toHaveBeenCalledWith('Asset not found', expect.anything());
  });

  it('closes the previous linked dialog while the next linked asset loads', () => {
    window.history.replaceState(null, '', '#assets?id=5');
    render(<AssetsScreen />);
    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-005');

    goTo(`#assets?id=${LOADING_ID}`);

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('closes the previous linked dialog when the next linked asset fails to load', () => {
    window.history.replaceState(null, '', '#assets?id=5');
    render(<AssetsScreen />);

    goTo('#assets?id=500');

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(window.location.hash).toBe('#assets?id=500');
  });

  it('drops a still-loading link when an asset is opened from the list', () => {
    window.history.replaceState(null, '', `#assets?id=${LOADING_ID}`);
    render(<AssetsScreen />);
    expect(useAsset).toHaveBeenLastCalledWith(LOADING_ID, { addToStore: false });

    fireEvent.click(screen.getByRole('button', { name: 'row LAP-001' }));

    // The link is gone, so its request finishing later cannot replace the dialog.
    expect(useAsset).toHaveBeenLastCalledWith(null, { addToStore: false });
    expect(window.location.hash).toBe('#assets');
    expect(screen.getByRole('dialog')).toHaveTextContent('details LAP-001');
  });

  it('keeps Share disabled until the asset list has loaded', () => {
    vi.mocked(useAssets).mockReturnValue({ isLoading: true } as unknown as ReturnType<typeof useAssets>);
    window.history.replaceState(null, '', '#assets');
    render(<AssetsScreen />);

    expect(screen.getByRole('button', { name: 'Share' })).toBeDisabled();
  });

  it('enables Share once the list has loaded with assets', () => {
    window.history.replaceState(null, '', '#assets');
    render(<AssetsScreen />);

    expect(screen.getByRole('button', { name: 'Share' })).toBeEnabled();
  });
});
