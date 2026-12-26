import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react';
import AcceptInviteScreen from './AcceptInviteScreen';
import { useAuthStore } from '@/stores/authStore';
import { authApi } from '@/lib/api/auth';

vi.mock('react-hot-toast', () => ({ default: { error: vi.fn(), success: vi.fn() } }));
vi.mock('@/lib/api/auth', () => ({
  authApi: { refresh: vi.fn(), login: vi.fn(), signup: vi.fn(), logout: vi.fn(), getInvitationInfo: vi.fn() },
}));
vi.mock('@/lib/api/orgs', () => ({ orgsApi: { getProfile: vi.fn(), setCurrentOrg: vi.fn(), acceptInvitation: vi.fn() } }));
vi.mock('@/lib/cache/orgScopedCache', () => ({
  invalidateAllOrgScopedData: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('@/lib/queryClient', () => ({ queryClient: {} }));

/** Someone signed in as A opens an invitation sent to B, and switches accounts. */
describe('accepting an invitation for another account', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.location.hash = '#accept-invite?token=inv-1';
    useAuthStore.setState({
      token: 'a-access',
      refreshToken: 'a-refresh',
      isAuthenticated: true,
      user: { id: 1, email: 'a@example.com', name: 'A', created_at: '', updated_at: '' },
    });
    vi.mocked(authApi.getInvitationInfo).mockResolvedValue({
      data: { data: { org_name: 'Org B', org_identifier: 'org-b', role: 'member', email: 'b@example.com', user_exists: true } },
    } as any);
  });

  afterEach(() => cleanup());

  it('a slow logout answer does not pull them back to the login form after they have moved on', async () => {
    let answerLogout: () => void = () => {};
    vi.mocked(authApi.logout).mockImplementation(() => new Promise((r) => (answerLogout = () => r({} as any))));

    render(<AcceptInviteScreen token="inv-1" />);
    fireEvent.click(await screen.findByTestId('logout-continue-button'));

    await waitFor(() => expect(window.location.hash).toMatch(/^#login\?returnTo=accept-invite/));
    // They log in as B and are taken on, then the server answers the logout.
    window.location.hash = '#scan';
    answerLogout();
    await new Promise((r) => setTimeout(r, 0));

    expect(window.location.hash).toBe('#scan');
  });
});
