import '@testing-library/jest-dom';
import { describe, it, expect, beforeAll, afterAll, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, cleanup, waitFor, act } from '@testing-library/react';

/**
 * Back/Forward through an `#assets?id=` link, with App's hash router and store
 * subscriber and TabNavigation's popstate handler mounted together. The screens
 * are stubs: what is under test is the URL and tab the two of them agree on.
 */
vi.mock('@/components/AssetsScreen', () => ({ default: () => <div data-testid="assets-screen" /> }));
vi.mock('@/components/LocateScreen', () => ({ default: () => <div data-testid="locate-screen" /> }));
vi.mock('@/components/InventoryScreen', () => ({ default: () => <div data-testid="scan-screen" /> }));
vi.mock('@/lib/openreplay', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/openreplay')>()),
  initOpenReplay: vi.fn(),
  trackPageView: vi.fn(),
}));

import App from './App';
import { useUIStore } from '@/stores';
import { useAuthStore } from '@/stores/authStore';
import { useOrgStore } from '@/stores/orgStore';
import { assetIdFromHash } from '@/lib/routing/assetLink';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const FAR_FUTURE_JWT = `header.${btoa(JSON.stringify({ exp: 4102444800 }))}.sig`;

const renderApp = () =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <App />
    </QueryClientProvider>
  );

function signIn() {
  useAuthStore.setState({
    isAuthenticated: true,
    token: FAR_FUTURE_JWT,
    profile: null,
    fetchProfile: async () => {},
  } as never);
  useOrgStore.setState({
    currentRole: 'owner',
    currentOrg: {
      id: 1,
      name: 'Acme',
      identifier: 'acme',
      role: 'owner',
      is_entitled: true,
      subscription_enabled: true,
      subscription_expires_at: null,
      capabilities: [],
    } as never,
  } as never);
}

describe('App history through an asset link', () => {
  beforeAll(() => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));
  });

  afterAll(() => vi.unstubAllGlobals());

  beforeEach(() => {
    signIn();
  });

  afterEach(() => {
    cleanup();
    window.history.replaceState(null, '', '#');
  });

  it('returns to the same asset link on Back, and leaves it again on Forward', async () => {
    window.history.replaceState(null, '', '#assets?id=5');
    useUIStore.setState({ activeTab: 'assets' } as never);
    renderApp();
    await waitFor(() => expect(screen.getByTestId('assets-screen')).toBeInTheDocument());
    expect(window.history.state).toEqual({ tab: 'assets' });

    // Locate on one of the asset's tags.
    act(() => {
      window.location.hash = '#locate?epc=ABC';
    });
    await waitFor(() => expect(useUIStore.getState().activeTab).toBe('locate'));
    expect(window.history.state).toEqual({ tab: 'locate' });

    act(() => {
      window.history.back();
    });
    await waitFor(() => expect(useUIStore.getState().activeTab).toBe('assets'));
    // Let any late popstate/hashchange listeners run before checking the URL.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(window.location.hash).toBe('#assets?id=5');
    expect(assetIdFromHash()).toBe(5);
    expect(useUIStore.getState().activeTab).toBe('assets');

    act(() => {
      window.history.forward();
    });
    await waitFor(() => expect(useUIStore.getState().activeTab).toBe('locate'));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(window.location.hash).toBe('#locate?epc=ABC');
  });
});
