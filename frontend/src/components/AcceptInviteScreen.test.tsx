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

/** Opening an invitation link on a page load, before a stored session has resumed. */
describe('opening an invitation while the session resumes', () => {
  const inviteForB = {
    data: { data: { org_name: 'Org B', org_identifier: 'org-b', role: 'member', email: 'b@example.com', user_exists: true } },
  } as any;
  const userB = { id: 2, email: 'b@example.com', name: 'B', created_at: '', updated_at: '' };

  beforeEach(() => {
    vi.clearAllMocks();
    window.location.hash = '#accept-invite?token=inv-1';
  });

  afterEach(() => cleanup());

  it('waits for the session instead of sending a signed-in user to the login form', async () => {
    useAuthStore.setState({
      token: null,
      refreshToken: 'b-refresh',
      isAuthenticated: false,
      isResumingSession: true,
      user: userB,
    });
    vi.mocked(authApi.getInvitationInfo).mockResolvedValue(inviteForB);

    render(<AcceptInviteScreen token="inv-1" />);
    await new Promise((r) => setTimeout(r, 0));
    expect(window.location.hash).toBe('#accept-invite?token=inv-1');

    // The session resumes.
    useAuthStore.setState({ token: 'b-access', isAuthenticated: true, isResumingSession: false });

    expect(await screen.findByTestId('accept-invite-button')).toBeInTheDocument();
    expect(window.location.hash).toBe('#accept-invite?token=inv-1');
  });

  it('looks the invitation up only once the session has resumed', async () => {
    useAuthStore.setState({ token: null, refreshToken: 'b-refresh', isAuthenticated: false, isResumingSession: true, user: userB });
    // Offline during the resume: a lookup then would fail, and the error would stick.
    vi.mocked(authApi.getInvitationInfo).mockImplementation(() =>
      useAuthStore.getState().isResumingSession ? Promise.reject(new Error('offline')) : Promise.resolve(inviteForB)
    );

    render(<AcceptInviteScreen token="inv-1" />);
    await new Promise((r) => setTimeout(r, 0));
    expect(authApi.getInvitationInfo).not.toHaveBeenCalled();

    useAuthStore.setState({ token: 'b-access', isAuthenticated: true, isResumingSession: false });

    expect(await screen.findByTestId('accept-invite-button')).toBeInTheDocument();
  });

  it('sends someone whose session could not resume to the login form', async () => {
    useAuthStore.setState({ token: null, refreshToken: 'b-refresh', isAuthenticated: false, isResumingSession: true, user: userB });
    vi.mocked(authApi.getInvitationInfo).mockResolvedValue(inviteForB);

    render(<AcceptInviteScreen token="inv-1" />);
    await new Promise((r) => setTimeout(r, 0));

    // The refresh token was refused.
    useAuthStore.setState({ refreshToken: null, user: null, isResumingSession: false });

    await waitFor(() => expect(window.location.hash).toMatch(/^#login\?returnTo=accept-invite/));
  });

  it('ignores the answer it asked for before the user was signed in', async () => {
    useAuthStore.setState({
      token: null,
      refreshToken: null,
      isAuthenticated: false,
      isResumingSession: false,
      user: null,
    });
    let answerFirst: () => void = () => {};
    vi.mocked(authApi.getInvitationInfo)
      .mockImplementationOnce(() => new Promise((r) => (answerFirst = () => r(inviteForB))))
      .mockResolvedValue(inviteForB);

    render(<AcceptInviteScreen token="inv-1" />);
    await waitFor(() => expect(authApi.getInvitationInfo).toHaveBeenCalledTimes(1));

    // Signed in before the first answer came back.
    useAuthStore.setState({ token: 'b-access', refreshToken: 'b-refresh', isAuthenticated: true, user: userB });
    await waitFor(() => expect(authApi.getInvitationInfo).toHaveBeenCalledTimes(2));
    answerFirst();
    await new Promise((r) => setTimeout(r, 0));

    expect(window.location.hash).toBe('#accept-invite?token=inv-1');
  });
});
