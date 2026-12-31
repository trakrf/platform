import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react';
import CreateOrgScreen from './CreateOrgScreen';
import toast from 'react-hot-toast';
import { useOrgStore } from '@/stores';
import { useAuthStore } from '@/stores/authStore';
import { authApi } from '@/lib/api/auth';

vi.mock('react-hot-toast', () => ({ default: { error: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/api/auth', () => ({
  authApi: { refresh: vi.fn(), login: vi.fn(), signup: vi.fn(), logout: vi.fn() },
}));
vi.mock('@/lib/api/orgs', () => ({
  orgsApi: { getProfile: vi.fn().mockResolvedValue({ data: { data: { id: 2, current_org: null } } }), setCurrentOrg: vi.fn() },
}));

describe('creating an organization', () => {
  beforeEach(() => {
    window.location.hash = '#create-org';
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it('sends someone whose session has ended to the login screen', async () => {
    useAuthStore.setState({ token: null, refreshToken: null, isAuthenticated: false });
    useOrgStore.setState({
      createOrg: vi.fn().mockRejectedValue({ response: { status: 401, data: {} } }),
    });

    render(<CreateOrgScreen />);
    fireEvent.change(screen.getByPlaceholderText('My Organization'), {
      target: { value: 'Acme Logistics' },
    });
    fireEvent.submit(screen.getByPlaceholderText('My Organization').closest('form')!);

    await waitFor(() => expect(window.location.hash).toBe('#login'));
  });

  it('keeps the form when the session could not be renewed for lack of an answer', async () => {
    // The refresh timed out or got a 502: the session and its tokens are kept,
    // and only this request failed.
    useAuthStore.setState({ token: 'a-access', refreshToken: 'a-refresh', isAuthenticated: true });
    useOrgStore.setState({
      createOrg: vi.fn().mockRejectedValue({ response: { status: 401, data: {} } }),
    });

    render(<CreateOrgScreen />);
    fireEvent.change(screen.getByPlaceholderText('My Organization'), { target: { value: 'Acme Logistics' } });
    fireEvent.submit(screen.getByPlaceholderText('My Organization').closest('form')!);

    expect(await screen.findByText(/couldn't reach the server/i)).toBeTruthy();
    expect(window.location.hash).toBe('#create-org');
    expect(toast.error).not.toHaveBeenCalled();
    expect((screen.getByPlaceholderText('My Organization') as HTMLInputElement).value).toBe('Acme Logistics');
  });

  it('does not send the form while a stored session is still resuming', async () => {
    const createOrg = vi.fn();
    useAuthStore.setState({ token: null, refreshToken: 'a-refresh', isAuthenticated: false, isResumingSession: true });
    useOrgStore.setState({ createOrg });

    render(<CreateOrgScreen />);
    fireEvent.change(screen.getByPlaceholderText('My Organization'), { target: { value: 'Acme Logistics' } });
    fireEvent.submit(screen.getByPlaceholderText('My Organization').closest('form')!);

    expect(createOrg).not.toHaveBeenCalled();
    expect((screen.getByRole('button', { name: /create organization/i }) as HTMLButtonElement).disabled).toBe(true);
    useAuthStore.setState({ isResumingSession: false });
  });

  it('keeps the form when a session resuming on page load could not be renewed', async () => {
    // A page load drops the expired access token and keeps the refresh token.
    useAuthStore.setState({ token: null, refreshToken: 'a-refresh', isAuthenticated: false });
    useOrgStore.setState({
      createOrg: vi.fn().mockRejectedValue({ response: { status: 401, data: {} } }),
    });

    render(<CreateOrgScreen />);
    fireEvent.change(screen.getByPlaceholderText('My Organization'), { target: { value: 'Acme Logistics' } });
    fireEvent.submit(screen.getByPlaceholderText('My Organization').closest('form')!);

    expect(await screen.findByText(/couldn't reach the server/i)).toBeTruthy();
    expect(window.location.hash).toBe('#create-org');
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('leaves someone who logged in again while it was out on the screen', async () => {
    let refuse: () => void = () => {};
    useOrgStore.setState({
      createOrg: vi.fn(
        () => new Promise((_, reject) => (refuse = () => reject({ response: { status: 401, data: {} } })))
      ) as any,
    });
    vi.mocked(authApi.login).mockResolvedValue({
      data: {
        data: {
          access_token: 'b-access',
          refresh_token: 'b-refresh',
          user: { id: 2, email: 'b@example.com', name: 'B', created_at: '', updated_at: '' },
        },
      },
    } as any);

    render(<CreateOrgScreen />);
    fireEvent.change(screen.getByPlaceholderText('My Organization'), { target: { value: 'Acme Logistics' } });
    fireEvent.submit(screen.getByPlaceholderText('My Organization').closest('form')!);
    await waitFor(() => expect(useOrgStore.getState().createOrg).toHaveBeenCalled());
    await useAuthStore.getState().login('b@example.com', 'password');
    refuse();

    await new Promise((r) => setTimeout(r, 0));
    expect(window.location.hash).toBe('#create-org');
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('says nothing to someone who logged out while it was out', async () => {
    let refuse: () => void = () => {};
    useOrgStore.setState({
      createOrg: vi.fn(
        () => new Promise((_, reject) => (refuse = () => reject({ response: { status: 401, data: {} } })))
      ) as any,
    });
    useAuthStore.setState({ token: 'a-access', refreshToken: 'a-refresh', isAuthenticated: true });
    vi.mocked(authApi.logout).mockResolvedValue({} as any);

    render(<CreateOrgScreen />);
    fireEvent.change(screen.getByPlaceholderText('My Organization'), { target: { value: 'Acme Logistics' } });
    fireEvent.submit(screen.getByPlaceholderText('My Organization').closest('form')!);
    await waitFor(() => expect(useOrgStore.getState().createOrg).toHaveBeenCalled());
    await useAuthStore.getState().logout();
    refuse();

    await new Promise((r) => setTimeout(r, 0));
    expect(window.location.hash).toBe('#create-org');
    expect(toast.error).not.toHaveBeenCalled();
  });
});
