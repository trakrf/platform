import React, { type ReactNode } from 'react';
import { renderHook, waitFor, act } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { useAsset } from './useAsset';
import { useAssetMutations } from './useAssetMutations';
import { useAssetStore } from '@/stores/assets/assetStore';
import { useOrgStore } from '@/stores/orgStore';
import { assetsApi } from '@/lib/api/assets';
import { ensureOrgContext } from '@/lib/auth/orgContext';
import type { Asset } from '@/types/assets';

vi.mock('@/lib/api/assets');
vi.mock('@/lib/auth/orgContext');

const asset: Asset = {
  id: 5,
  org_id: 1,
  external_key: 'LAP-005',
  name: 'Laptop 5',
  type: 'device',
  description: '',
  valid_from: '2024-01-01T00:00:00Z',
  valid_to: null,
  metadata: {},
  is_active: true,
  created_at: '2024-01-01T00:00:00Z',
  updated_at: '2024-01-01T00:00:00Z',
  deleted_at: null,
} as Asset;

const notFound = () =>
  Object.assign(new Error('Request failed with status code 404'), { response: { status: 404 } });

const createWrapper = () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return function Wrapper({ children }: { children: ReactNode }) {
    return React.createElement(QueryClientProvider, { client: queryClient }, children);
  };
};

describe('useAsset for a linked asset', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAssetStore.getState().invalidateCache();
    useOrgStore.setState({ currentOrg: { id: 1 } } as never);
    vi.mocked(ensureOrgContext).mockResolvedValue(1);
    vi.mocked(assetsApi.get).mockResolvedValue({ data: { data: asset } } as never);
  });

  it('adds the fetched asset to the list store by default', async () => {
    const { result } = renderHook(() => useAsset(5), { wrapper: createWrapper() });

    await waitFor(() => expect(result.current.asset?.id).toBe(5));
    expect(useAssetStore.getState().cache.byId.has(5)).toBe(true);
  });

  it('keeps the asset out of the list store with addToStore: false', async () => {
    const { result } = renderHook(() => useAsset(5, { addToStore: false }), {
      wrapper: createWrapper(),
    });

    await waitFor(() => expect(result.current.asset?.id).toBe(5));
    expect(useAssetStore.getState().cache.byId.size).toBe(0);
  });

  it('stops returning a deleted asset, so its link reports not found', async () => {
    const { result } = renderHook(
      () => ({ linked: useAsset(5, { addToStore: false }), mutations: useAssetMutations() }),
      { wrapper: createWrapper() }
    );
    await waitFor(() => expect(result.current.linked.asset?.id).toBe(5));

    vi.mocked(assetsApi.delete).mockResolvedValue({ data: { deleted: true } } as never);
    vi.mocked(assetsApi.get).mockRejectedValue(notFound());
    await act(async () => {
      await result.current.mutations.delete(5);
    });

    await waitFor(() => expect(result.current.linked.error).toBeTruthy());
    expect(result.current.linked.asset).toBeNull();
  });
});
