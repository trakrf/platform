import '@testing-library/jest-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

// The page has its own axios instance. apiClient would attach the signed-in
// user's token, and send them to the login page if that token had expired.
const post = vi.hoisted(() => vi.fn());
vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof import('axios')>();
  return { ...actual, default: { ...actual.default, create: () => ({ post }) } };
});
vi.mock('@/lib/api/client', () => ({
  API_BASE_URL: '/api/v1',
  apiClient: { get: vi.fn(), post: vi.fn() },
}));
vi.mock('@/lib/openreplay', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/openreplay')>()),
  initOpenReplay: vi.fn(),
  trackPageView: vi.fn(),
}));

import App from '@/App';
import { initOpenReplay } from '@/lib/openreplay';
import { useAuthStore } from '@/stores/authStore';
import { useUIStore } from '@/stores';
import UnsubscribeScreen from './UnsubscribeScreen';

const STATE = '/notifications/unsubscribe/state';
const CHANGE = '/notifications/unsubscribe';
const get = vi.fn();
const change = vi.fn();

const state = (asset = false, organization = false) => ({
  data: {
    data: {
      email: 'o***@x.test',
      asset_name: 'Boat 1',
      organization_name: 'Yard A',
      asset_unsubscribed: asset,
      organization_unsubscribed: organization,
    },
  },
});
const httpError = (status: number) => Object.assign(new Error('failed'), { response: { status } });

const renderScreen = (ui = <UnsubscribeScreen />) =>
  render(<QueryClientProvider client={new QueryClient()}>{ui}</QueryClientProvider>);

const assetRow = () => screen.findByTestId('unsubscribe-asset');
const orgRow = () => screen.findByTestId('unsubscribe-organization');
const button = (row: HTMLElement, name: string) => within(row).getByRole('button', { name: new RegExp(`^${name}`) });

describe('UnsubscribeScreen', () => {
  beforeEach(() => {
    get.mockReset();
    change.mockReset();
    vi.mocked(initOpenReplay).mockClear();
    post.mockReset();
    post.mockImplementation((url: string, body: unknown) =>
      url === STATE ? get(body) : change(url, body)
    );
    window.location.hash = '#unsubscribe?token=1.2.sig';
  });
  afterEach(cleanup);

  it('shows whose alerts these are and changes nothing on opening', async () => {
    get.mockResolvedValue(state());
    renderScreen();
    expect(await assetRow()).toHaveTextContent('Boat 1');
    expect(await orgRow()).toHaveTextContent('Yard A');
    expect(screen.getByText(/o\*\*\*@x\.test/)).toBeInTheDocument();
    expect(get).toHaveBeenCalledWith({ token: '1.2.sig' });
    expect(change).not.toHaveBeenCalled();
  });

  it.each([
    ['asset', assetRow, state(true, false)],
    ['organization', orgRow, state(false, true)],
  ] as const)('switches off alerts for the %s only after confirming', async (scope, row, after) => {
    get.mockResolvedValue(state());
    change.mockResolvedValue(after);
    renderScreen();
    fireEvent.click(button(await row(), 'Switch off'));
    expect(change).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    await waitFor(() =>
      expect(change).toHaveBeenCalledWith(CHANGE, {
        token: '1.2.sig',
        scope,
        unsubscribed: true,
      })
    );
    await waitFor(async () => expect(button(await row(), 'Turn back on')).toBeEnabled());
    expect(screen.getByRole('status')).toHaveTextContent('Alerts switched off');
  });

  it('does nothing when the confirmation is cancelled', async () => {
    get.mockResolvedValue(state());
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Switch off'));
    fireEvent.click(screen.getByTestId('modal-cancel-button'));
    expect(screen.queryByTestId('modal-confirm-button')).not.toBeInTheDocument();
    expect(change).not.toHaveBeenCalled();
  });

  it('turns alerts back on', async () => {
    get.mockResolvedValue(state(true, false));
    change.mockResolvedValue(state());
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Turn back on'));
    await waitFor(async () => expect(button(await assetRow(), 'Switch off')).toBeEnabled());
    expect(change).toHaveBeenCalledWith(CHANGE, {
      token: '1.2.sig',
      scope: 'asset',
      unsubscribed: false,
    });
  });

  it('shows the asset as off, with nothing to press, while the whole organization is off', async () => {
    get.mockResolvedValue(state(false, true));
    renderScreen();
    const row = await assetRow();
    expect(within(row).getByText('Off')).toBeInTheDocument();
    expect(within(row).queryByRole('button')).not.toBeInTheDocument();
  });

  it('says so when a change fails, and allows another try', async () => {
    get.mockResolvedValue(state());
    change.mockRejectedValue(httpError(500));
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Switch off'));
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    expect(await screen.findByRole('alert')).toHaveTextContent('could not confirm');
    expect(button(await assetRow(), 'Switch off')).toBeEnabled();
  });

  it('says the link is not valid when the email is gone by the time of a change', async () => {
    get.mockResolvedValue(state());
    change.mockRejectedValue(httpError(404));
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Switch off'));
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    expect(await screen.findByRole('alert')).toHaveTextContent('This link is not valid');
    expect(screen.queryByTestId('unsubscribe-asset')).not.toBeInTheDocument();
  });

  it('asks for a short wait after too many changes', async () => {
    get.mockResolvedValue(state(true, false));
    change.mockRejectedValue(httpError(429));
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Turn back on'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Wait a minute');
  });

  it('lets keyboard and screen-reader users reach the confirmation, and returns them after', async () => {
    get.mockResolvedValue(state());
    renderScreen();
    const trigger = button(await assetRow(), 'Switch off');
    trigger.focus();
    expect(screen.getByTestId('unsubscribe-page')).toHaveAttribute('aria-modal', 'true');
    fireEvent.click(trigger);
    expect(screen.getByTestId('unsubscribe-page')).not.toHaveAttribute('aria-modal');
    expect(screen.getByTestId('modal-confirm-button')).toHaveFocus();
    fireEvent.click(screen.getByTestId('modal-cancel-button'));
    expect(trigger).toHaveFocus();
  });

  it('explains a link that is not valid', async () => {
    get.mockRejectedValue(httpError(404));
    renderScreen();
    expect(await screen.findByRole('alert')).toHaveTextContent('This link is not valid');
    expect(get).toHaveBeenCalledTimes(1);
  });

  it('explains a link with no token without asking the server', async () => {
    window.location.hash = '#unsubscribe';
    renderScreen();
    expect(await screen.findByRole('alert')).toHaveTextContent('This link is not valid');
    expect(get).not.toHaveBeenCalled();
  });

  it('offers another try when the page could not load', async () => {
    get.mockRejectedValueOnce(httpError(503)).mockResolvedValue(state());
    renderScreen();
    fireEvent.click(await screen.findByRole('button', { name: 'Try again' }));
    expect(await assetRow()).toBeInTheDocument();
  });

  it('follows a second link opened in the same tab', async () => {
    get.mockResolvedValue(state());
    renderScreen();
    await assetRow();
    act(() => {
      window.location.hash = '#unsubscribe?token=9.9.sig';
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith({ token: '9.9.sig' })
    );
  });

  it.each([false, true])('opens from the email link without the app around it (signed in: %s)', async (signedIn) => {
    get.mockResolvedValue(state());
    useAuthStore.setState({
      isAuthenticated: signedIn,
      token: null,
      initialize: () => {},
      fetchProfile: async () => {},
      user: signedIn ? { must_change_password: true } : null,
    } as never);
    useUIStore.setState({ activeTab: 'scan' } as never);
    renderScreen(<App />);
    expect(await assetRow()).toBeInTheDocument();
    expect(screen.queryByTestId('desktop-sidebar')).not.toBeInTheDocument();
    expect(window.location.hash).toBe('#unsubscribe?token=1.2.sig');
  });

  it('starts no session or recording until the visitor goes on to the app', async () => {
    get.mockResolvedValue(state());
    const initialize = vi.fn();
    const fetchProfile = vi.fn();
    useAuthStore.setState({ isAuthenticated: true, initialize, fetchProfile, user: null } as never);
    useUIStore.setState({ activeTab: 'scan' } as never);
    renderScreen(<App />);
    await assetRow();
    expect(initialize).not.toHaveBeenCalled();
    expect(fetchProfile).not.toHaveBeenCalled();
    expect(initOpenReplay).not.toHaveBeenCalled();

    act(() => {
      window.location.hash = '#help';
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });
    await waitFor(() => expect(initialize).toHaveBeenCalledTimes(1));
    expect(fetchProfile).toHaveBeenCalledTimes(1);
    expect(initOpenReplay).toHaveBeenCalledTimes(1);
  });
});
