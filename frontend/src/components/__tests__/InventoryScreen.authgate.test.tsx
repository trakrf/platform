import React, { type ReactNode } from 'react';
import '@testing-library/jest-dom';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import toast from 'react-hot-toast';
import InventoryScreen from '@/components/InventoryScreen';
import { useTagStore, useAuthStore } from '@/stores';
import { assetsApi } from '@/lib/api/assets';
import { locationsApi } from '@/lib/api/locations';
import { stubViewportWidth } from '@test-utils/viewport';

vi.mock('react-hot-toast', () => ({
  default: vi.fn(),
}));

// This suite is about the Reconcile auth gate, but it renders the whole
// InventoryScreen, which mounts useAssets()/useLocations() on every render. Those
// were previously left unmocked: when the test authenticates, they issued real
// GET /assets and GET /locations requests (TRA-1052). Stub the modules so the
// screen mounts with empty data and the gate assertions stand on their own.
vi.mock('@/lib/api/assets');
vi.mock('@/lib/api/locations');

const renderWithQueryClient = () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const Wrapper = ({ children }: { children: ReactNode }) =>
    React.createElement(QueryClientProvider, { client: queryClient }, children);
  return render(<InventoryScreen />, { wrapper: Wrapper });
};

describe('InventoryScreen Reconcile auth gate', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.mocked(toast).mockClear();
    sessionStorage.clear();
    window.location.hash = '';
  });

  beforeEach(() => {
    // Desktop width, where Reconcile is a toolbar button rather than a menu item.
    stubViewportWidth(1280);
    useTagStore.getState().clearTags();
    useAuthStore.setState({ isAuthenticated: false, token: null, user: null });
    sessionStorage.clear();
    window.location.hash = '';

    vi.mocked(assetsApi.list).mockResolvedValue({
      data: { data: [], limit: 25, offset: 0, total_count: 0 },
    } as never);
    vi.mocked(locationsApi.list).mockResolvedValue({
      data: { data: [], limit: 100, offset: 0, total_count: 0 },
    } as never);
  });

  it('shows upsell toast and stays on inventory when an unauthenticated user clicks Reconcile', async () => {
    const clickSpy = vi.spyOn(HTMLInputElement.prototype, 'click');

    renderWithQueryClient();

    const reconcileButton = screen.getAllByRole('button', { name: /reconcile/i })[0];
    fireEvent.click(reconcileButton);

    await waitFor(() => {
      expect(toast).toHaveBeenCalledWith(
        'Reconciliation is a paid feature. Log in to start your free trial.'
      );
    });
    expect(sessionStorage.getItem('redirectAfterLogin')).toBeNull();
    expect(window.location.hash).toBe('');
    expect(clickSpy).not.toHaveBeenCalled();

    clickSpy.mockRestore();
  });

  it('opens file picker for authenticated users without toasting', async () => {
    useAuthStore.setState({
      isAuthenticated: true,
      token: 'test-token',
      user: { id: 1, email: 't@e.st' } as never,
    });
    const clickSpy = vi.spyOn(HTMLInputElement.prototype, 'click');

    renderWithQueryClient();

    const reconcileButton = screen.getAllByRole('button', { name: /reconcile/i })[0];
    fireEvent.click(reconcileButton);

    expect(clickSpy).toHaveBeenCalledTimes(1);
    expect(toast).not.toHaveBeenCalled();
    expect(window.location.hash).toBe('');
    expect(sessionStorage.getItem('redirectAfterLogin')).toBeNull();

    clickSpy.mockRestore();
  });

  it('does not render a Download Sample menu item', () => {
    renderWithQueryClient();

    expect(screen.queryByRole('button', { name: /sample/i })).not.toBeInTheDocument();
    expect(screen.queryByTitle(/download sample/i)).not.toBeInTheDocument();
  });
});
