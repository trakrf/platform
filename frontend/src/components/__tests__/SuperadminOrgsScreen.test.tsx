import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, vi } from 'vitest';
import { render, screen, waitFor, fireEvent, cleanup } from '@testing-library/react';
import SuperadminOrgsScreen from '@/components/SuperadminOrgsScreen';
import { orgsApi } from '@/lib/api/orgs';

vi.mock('@/lib/api/orgs', () => ({
  orgsApi: {
    listAllOrgs: vi.fn(),
    // The waiting-alerts section has its own tests; here it shows nothing waiting.
    listWaitingAlerts: vi.fn(() => Promise.resolve({ data: { data: [] } })),
  },
}));

describe('SuperadminOrgsScreen (TRA-949)', () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it('lists all orgs with member count and a link into the org edit screen', async () => {
    vi.mocked(orgsApi.listAllOrgs).mockResolvedValueOnce({
      data: {
        data: [
          {
            id: 42,
            name: 'Acme Co',
            identifier: 'acme-co',
            subscription_enabled: true,
            subscription_expires_at: null,
            is_entitled: true,
            member_count: 3,
          },
          {
            id: 7,
            name: 'Lapsed LLC',
            identifier: 'lapsed-llc',
            subscription_enabled: false,
            subscription_expires_at: null,
            is_entitled: false,
            fixed_reader_count: 2,
            member_count: 0,
          },
        ],
      },
    } as Awaited<ReturnType<typeof orgsApi.listAllOrgs>>);

    render(<SuperadminOrgsScreen />);

    expect(await screen.findByText('Acme Co')).toBeInTheDocument();
    expect(screen.getByText('Lapsed LLC')).toBeInTheDocument();
    expect(screen.getByText('Active')).toBeInTheDocument();
    expect(screen.getByText('Cut off')).toBeInTheDocument();
    // A cut-off org's fixed readers still publish; the operator must see that.
    expect(screen.getByText('2 fixed readers not recorded')).toBeInTheDocument();
    // Member counts are surfaced.
    expect(screen.getByText('3')).toBeInTheDocument();
    // Each row links into the existing org edit screen by id.
    const link = screen.getByRole('link', { name: /acme co/i });
    expect(link).toHaveAttribute('href', '#org-settings?org=42');
  });

  it('filters the list by name (case-insensitive substring)', async () => {
    vi.mocked(orgsApi.listAllOrgs).mockResolvedValueOnce({
      data: {
        data: [
          { id: 42, name: 'Acme Co', identifier: 'acme-co', subscription_enabled: true, subscription_expires_at: null, is_entitled: true, member_count: 3 },
          { id: 7, name: 'Lapsed LLC', identifier: 'lapsed-llc', subscription_enabled: false, subscription_expires_at: null, is_entitled: false, member_count: 0 },
          { id: 9, name: 'Globex', identifier: 'globex', subscription_enabled: true, subscription_expires_at: null, is_entitled: true, member_count: 1 },
        ],
      },
    } as Awaited<ReturnType<typeof orgsApi.listAllOrgs>>);

    render(<SuperadminOrgsScreen />);
    await screen.findByText('Acme Co');

    fireEvent.change(screen.getByLabelText(/filter/i), { target: { value: 'la' } });

    // Only "Lapsed LLC" contains "la" (case-insensitive); others are hidden.
    expect(screen.getByText('Lapsed LLC')).toBeInTheDocument();
    expect(screen.queryByText('Acme Co')).not.toBeInTheDocument();
    expect(screen.queryByText('Globex')).not.toBeInTheDocument();
  });

  it('shows a no-match message when the filter matches nothing', async () => {
    vi.mocked(orgsApi.listAllOrgs).mockResolvedValueOnce({
      data: {
        data: [
          { id: 42, name: 'Acme Co', identifier: 'acme-co', subscription_enabled: true, subscription_expires_at: null, is_entitled: true, member_count: 3 },
        ],
      },
    } as Awaited<ReturnType<typeof orgsApi.listAllOrgs>>);

    render(<SuperadminOrgsScreen />);
    await screen.findByText('Acme Co');

    fireEvent.change(screen.getByLabelText(/filter/i), { target: { value: 'zzz' } });

    expect(screen.queryByText('Acme Co')).not.toBeInTheDocument();
    expect(screen.getByText(/no organizations match/i)).toBeInTheDocument();
  });

  // TRA-1027: the list is where an operator scans grant state across every org,
  // so the capability set is a column rather than something you open each org
  // to discover.
  it('shows each org capability set, and says so when there is none', async () => {
    vi.mocked(orgsApi.listAllOrgs).mockResolvedValueOnce({
      data: {
        data: [
          { id: 42, name: 'Acme Co', identifier: 'acme-co', subscription_enabled: true, subscription_expires_at: null, is_entitled: true, member_count: 3, capabilities: ['geofence', 'mustering'] },
          { id: 7, name: 'Bare Co', identifier: 'bare-co', subscription_enabled: true, subscription_expires_at: null, is_entitled: true, member_count: 1, capabilities: [] },
        ],
      },
    } as Awaited<ReturnType<typeof orgsApi.listAllOrgs>>);

    render(<SuperadminOrgsScreen />);
    await screen.findByText('Acme Co');

    expect(screen.getByText('geofence')).toBeInTheDocument();
    expect(screen.getByText('mustering')).toBeInTheDocument();
    // Zero grants is the default for most orgs and must read as a real state,
    // not a blank cell that looks like missing data.
    expect(screen.getByText(/^none$/i)).toBeInTheDocument();
  });

  it('shows an empty state when there are no orgs', async () => {
    vi.mocked(orgsApi.listAllOrgs).mockResolvedValueOnce({
      data: { data: [] },
    } as Awaited<ReturnType<typeof orgsApi.listAllOrgs>>);

    render(<SuperadminOrgsScreen />);

    await waitFor(() => {
      expect(screen.getByText(/no organizations/i)).toBeInTheDocument();
    });
  });
});
