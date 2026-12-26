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
