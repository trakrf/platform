import '@testing-library/jest-dom';
import { describe, it, expect, beforeAll, afterAll, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, cleanup, fireEvent, act } from '@testing-library/react';

/**
 * Keyboard focus and the content area. The content area is the page's
 * scroller, so PageDown, Space and the arrow keys do nothing until focus is
 * inside it. Scaffolding mirrors App.signedOut.test.tsx.
 */
vi.mock('@/lib/openreplay', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/openreplay')>()),
  initOpenReplay: vi.fn(),
  trackPageView: vi.fn(),
}));
vi.mock('@/components/InventoryScreen', () => ({
  default: () => <div data-testid="scan-screen"><input aria-label="New asset name" /></div>,
}));
vi.mock('@/components/LoginScreen', () => ({ default: () => <div data-testid="login-screen" /> }));
vi.mock('@/components/auth/ForcedPasswordChangeScreen', () => ({
  default: () => <div data-testid="forced-password-change" />,
}));

import App from './App';
import { useUIStore } from '@/stores';
import { useAuthStore } from '@/stores/authStore';
import { useOrgStore } from '@/stores/orgStore';

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const renderApp = () =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <App />
    </QueryClientProvider>
  );

const FAR_FUTURE_JWT = `header.${btoa(JSON.stringify({ exp: 4102444800 }))}.sig`;

describe('App content area focus', () => {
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
    sessionStorage.clear();
    useAuthStore.setState({
      isAuthenticated: false,
      token: null,
      user: null,
      profile: null,
      fetchProfile: async () => {},
    } as never);
    useOrgStore.setState({ currentRole: null, currentOrg: null } as never);
    window.location.hash = '#scan';
    useUIStore.setState({ activeTab: 'scan' } as never);
  });

  afterEach(() => {
    cleanup();
    window.location.hash = '';
  });

  it('moves focus into the page when a header control changes the page', async () => {
    renderApp();
    const logIn = screen.getByRole('button', { name: 'Log In' });
    logIn.focus();
    expect(logIn).toHaveFocus();

    fireEvent.click(logIn);

    expect(useUIStore.getState().activeTab).toBe('login');
    expect(screen.getByRole('main')).toHaveFocus();
    await screen.findByTestId('login-screen');
  });

  it('drops a half-filled form when another tab changes the org', async () => {
    renderApp();
    fireEvent.change(await screen.findByLabelText('New asset name'), { target: { value: 'for org A' } });

    act(() => useAuthStore.setState((s) => ({ takeovers: s.takeovers + 1 })));

    expect(screen.getByLabelText('New asset name')).toHaveValue('');
    expect(await screen.findByText(/changed in another tab/)).toBeInTheDocument();
  });

  it('takes focus when the shell first appears, after a forced password change', async () => {
    useAuthStore.setState({
      isAuthenticated: true,
      token: FAR_FUTURE_JWT,
      profile: { must_change_password: true },
    } as never);
    renderApp();
    await screen.findByTestId('forced-password-change');
    expect(screen.queryByRole('main')).not.toBeInTheDocument();

    // Same tab before and after: only the shell coming back can trigger this.
    act(() => useAuthStore.setState({ profile: { must_change_password: false } } as never));

    expect(screen.getByRole('main')).toHaveFocus();
    await screen.findByTestId('scan-screen');
  });

  it('leaves focus in a dialog that is open outside the page', () => {
    renderApp();
    const dialog = document.body.appendChild(document.createElement('div'));
    dialog.setAttribute('role', 'dialog');
    const confirm = dialog.appendChild(document.createElement('button'));
    confirm.focus();

    act(() => useUIStore.getState().setActiveTab('login'));

    expect(confirm).toHaveFocus();
    dialog.remove();
  });
});
