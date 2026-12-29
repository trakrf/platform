import '@testing-library/jest-dom';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, waitFor, cleanup, fireEvent } from '@testing-library/react';
import MembersScreen from '@/components/MembersScreen';
import { useOrgStore, useAuthStore } from '@/stores';
import { orgsApi } from '@/lib/api/orgs';

// Mock the API
vi.mock('@/lib/api/orgs', () => ({
  orgsApi: {
    listMembers: vi.fn(),
    updateMemberRole: vi.fn(),
    removeMember: vi.fn(),
    addMember: vi.fn(),
    listInvitations: vi.fn(),
  },
}));

// Mock react-hot-toast
vi.mock('react-hot-toast', () => ({
  default: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

describe('MembersScreen', () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  beforeEach(() => {
    // Set up store with current org
    useOrgStore.setState({
      currentOrg: { id: 1, name: 'Test Org', role: 'admin' },
      currentRole: 'admin',
      orgs: [],
    });
    useAuthStore.setState({
      profile: {
        id: 1,
        email: 'test@example.com',
        name: 'Test User',
        is_superadmin: false,
        current_org: { id: 1, name: 'Test Org', role: 'admin' },
        orgs: [],
      },
      user: null,
      token: null,
      isAuthenticated: true,
      isLoading: false,
      error: null,
      profileLoading: false,
    });
  });

  it('should handle null members response without crashing (TRA-181)', async () => {
    // Simulate backend returning null (the bug condition we fixed)
    vi.mocked(orgsApi.listMembers).mockResolvedValueOnce({
      data: { data: null },
    } as ReturnType<typeof orgsApi.listMembers>);

    // Should not throw - this was the original bug
    render(<MembersScreen />);

    await waitFor(() => {
      expect(screen.getByText('No members found.')).toBeInTheDocument();
    });
  });

  it('should handle empty array members response', async () => {
    vi.mocked(orgsApi.listMembers).mockResolvedValueOnce({
      data: { data: [] },
    } as ReturnType<typeof orgsApi.listMembers>);

    render(<MembersScreen />);

    await waitFor(() => {
      expect(screen.getByText('No members found.')).toBeInTheDocument();
    });
  });

  it('should display members when data is returned', async () => {
    vi.mocked(orgsApi.listMembers).mockResolvedValueOnce({
      data: {
        data: [
          {
            user_id: 1,
            name: 'Test User',
            email: 'test@example.com',
            role: 'admin',
            joined_at: '2025-01-01T00:00:00Z',
          },
        ],
      },
    } as ReturnType<typeof orgsApi.listMembers>);

    render(<MembersScreen />);

    await waitFor(() => {
      expect(screen.getByText('Test User')).toBeInTheDocument();
      expect(screen.getByText('test@example.com')).toBeInTheDocument();
    });
  });

  it('should show "No Organization Selected" when no current org', () => {
    useOrgStore.setState({
      currentOrg: null,
      currentRole: null,
      orgs: [],
    });

    render(<MembersScreen />);

    expect(screen.getByText('No Organization Selected')).toBeInTheDocument();
  });

  describe('Add member', () => {
    beforeEach(() => {
      window.__APP_CONFIG__ = { emailOff: true };
      vi.mocked(orgsApi.listMembers).mockResolvedValue({
        data: { data: [] },
      } as unknown as Awaited<ReturnType<typeof orgsApi.listMembers>>);
      vi.mocked(orgsApi.listInvitations).mockResolvedValue({
        data: { data: [] },
      } as unknown as Awaited<ReturnType<typeof orgsApi.listInvitations>>);
    });

    afterEach(() => {
      delete window.__APP_CONFIG__;
    });

    const setSuperadmin = () =>
      useAuthStore.setState((s) => ({
        profile: s.profile && { ...s.profile, is_superadmin: true },
      }));

    const submit = async () => {
      render(<MembersScreen />);
      fireEvent.click(await screen.findByRole('button', { name: 'Add member' }));
      fireEvent.change(screen.getByTestId('invite-email-input'), {
        target: { value: 'new@example.com' },
      });
      fireEvent.change(screen.getByTestId('invite-role-select'), {
        target: { value: 'manager' },
      });
      fireEvent.click(screen.getByTestId('invite-send-button'));
    };

    it('is hidden from an org admin who is not a superadmin', async () => {
      render(<MembersScreen />);
      await screen.findByText('No members found.');
      expect(screen.queryByRole('button', { name: 'Add member' })).not.toBeInTheDocument();
    });

    it('is hidden from a superadmin where invitations can be emailed', async () => {
      window.__APP_CONFIG__ = { emailOff: false };
      setSuperadmin();
      render(<MembersScreen />);
      await screen.findByText('No members found.');
      expect(screen.queryByRole('button', { name: 'Add member' })).not.toBeInTheDocument();
    });

    it('adds the person, then reloads members and pending invitations', async () => {
      setSuperadmin();
      vi.mocked(orgsApi.addMember).mockResolvedValueOnce(
        {} as Awaited<ReturnType<typeof orgsApi.addMember>>
      );
      await submit();

      await waitFor(() => {
        expect(orgsApi.addMember).toHaveBeenCalledWith(1, 'new@example.com', 'manager');
        expect(orgsApi.listMembers).toHaveBeenCalledTimes(2);
        expect(orgsApi.listInvitations).toHaveBeenCalledTimes(2);
      });
      expect(screen.queryByTestId('invite-email-input')).not.toBeInTheDocument();
    });

    it('shows the server error and keeps the dialog open', async () => {
      setSuperadmin();
      vi.mocked(orgsApi.addMember).mockRejectedValueOnce({
        response: { data: { error: { detail: 'No account found' } } },
      });
      await submit();

      expect(await screen.findByText('No account found')).toBeInTheDocument();
      expect(orgsApi.listMembers).toHaveBeenCalledTimes(1);
    });
  });
});
