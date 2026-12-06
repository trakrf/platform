import '@testing-library/jest-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

vi.mock('@/lib/api/client', () => ({ apiClient: { get: vi.fn(), post: vi.fn() } }));
vi.mock('@/lib/openreplay', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/openreplay')>()),
  initOpenReplay: vi.fn(),
  trackPageView: vi.fn(),
}));

import App from '@/App';
import { apiClient } from '@/lib/api/client';
import { useAuthStore } from '@/stores/authStore';
import { useUIStore } from '@/stores';
import UnsubscribeScreen from './UnsubscribeScreen';

const get = vi.mocked(apiClient.get);
const post = vi.mocked(apiClient.post);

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
    post.mockReset();
    window.location.hash = '#unsubscribe?token=1.2.sig';
  });
  afterEach(cleanup);

  it('shows whose alerts these are and changes nothing on opening', async () => {
    get.mockResolvedValue(state());
    renderScreen();
    expect(await assetRow()).toHaveTextContent('Boat 1');
    expect(await orgRow()).toHaveTextContent('Yard A');
    expect(screen.getByText(/o\*\*\*@x\.test/)).toBeInTheDocument();
    expect(get).toHaveBeenCalledWith('/notifications/unsubscribe', { params: { token: '1.2.sig' } });
    expect(post).not.toHaveBeenCalled();
  });

  it.each([
    ['asset', assetRow, state(true, false)],
    ['organization', orgRow, state(false, true)],
  ] as const)('switches off alerts for the %s only after confirming', async (scope, row, after) => {
    get.mockResolvedValue(state());
    post.mockResolvedValue(after);
    renderScreen();
    fireEvent.click(button(await row(), 'Switch off'));
    expect(post).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith('/notifications/unsubscribe', {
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
    expect(post).not.toHaveBeenCalled();
  });

  it('turns alerts back on', async () => {
    get.mockResolvedValue(state(true, false));
    post.mockResolvedValue(state());
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Turn back on'));
    await waitFor(async () => expect(button(await assetRow(), 'Switch off')).toBeEnabled());
    expect(post).toHaveBeenCalledWith('/notifications/unsubscribe', {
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
    post.mockRejectedValue(httpError(500));
    renderScreen();
    fireEvent.click(button(await assetRow(), 'Switch off'));
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    expect(await screen.findByRole('alert')).toHaveTextContent('could not confirm');
    expect(button(await assetRow(), 'Switch off')).toBeEnabled();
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
      expect(get).toHaveBeenLastCalledWith('/notifications/unsubscribe', { params: { token: '9.9.sig' } })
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
});
