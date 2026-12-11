import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, vi } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor, within } from '@testing-library/react';
import WaitingAlertsSection from '@/components/WaitingAlertsSection';
import { orgsApi } from '@/lib/api/orgs';
import type { WaitingAlertsOrg } from '@/types/org';

vi.mock('@/lib/api/orgs', () => ({
  orgsApi: {
    listWaitingAlerts: vi.fn(),
    stopWaitingAlerts: vi.fn(),
    stopAllWaitingAlerts: vi.fn(),
  },
}));

type ListResponse = Awaited<ReturnType<typeof orgsApi.listWaitingAlerts>>;
type StopResponse = Awaited<ReturnType<typeof orgsApi.stopWaitingAlerts>>;

const acme: WaitingAlertsOrg = {
  org_id: 42,
  org_name: 'Acme Co',
  count: 4,
  oldest_waiting_since: '2026-12-01T09:30:00Z',
};
const globex: WaitingAlertsOrg = {
  org_id: 9,
  org_name: 'Globex',
  count: 1,
  oldest_waiting_since: '2026-12-02T10:00:00Z',
};

function listReturns(...lists: WaitingAlertsOrg[][]) {
  for (const data of lists) {
    vi.mocked(orgsApi.listWaitingAlerts).mockResolvedValueOnce({ data: { data } } as ListResponse);
  }
}

function stopReturns(stopped: number) {
  return { data: { data: { stopped } } } as StopResponse;
}

describe('WaitingAlertsSection', () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it('lists how many alerts wait per org', async () => {
    listReturns([acme, globex]);
    render(<WaitingAlertsSection />);

    const acmeRow = (await screen.findByText('Acme Co')).closest('tr')!;
    expect(within(acmeRow).getByText('4')).toBeInTheDocument();
    expect(screen.getByText('Globex')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /stop all/i })).toBeInTheDocument();
  });

  it('says when nothing is waiting, without a stop-all button', async () => {
    listReturns([]);
    render(<WaitingAlertsSection />);

    expect(await screen.findByText(/no alerts are waiting/i)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /stop all/i })).not.toBeInTheDocument();
  });

  it('stops one org only after confirming, then reloads', async () => {
    listReturns([acme, globex], [globex]);
    vi.mocked(orgsApi.stopWaitingAlerts).mockResolvedValueOnce(stopReturns(4));
    render(<WaitingAlertsSection />);

    const acmeRow = (await screen.findByText('Acme Co')).closest('tr')!;
    fireEvent.click(within(acmeRow).getByRole('button', { name: /stop/i }));
    expect(orgsApi.stopWaitingAlerts).not.toHaveBeenCalled();
    expect(screen.getByRole('dialog')).toHaveTextContent(/acme co/i);

    fireEvent.click(screen.getByTestId('modal-confirm-button'));

    await waitFor(() => expect(orgsApi.stopWaitingAlerts).toHaveBeenCalledWith(42));
    expect(await screen.findByText(/stopped 4 alerts/i)).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText('Acme Co')).not.toBeInTheDocument());
    expect(screen.getByText('Globex')).toBeInTheDocument();
    expect(orgsApi.stopAllWaitingAlerts).not.toHaveBeenCalled();
  });

  it('does nothing when the confirmation is cancelled', async () => {
    listReturns([acme]);
    render(<WaitingAlertsSection />);

    const acmeRow = (await screen.findByText('Acme Co')).closest('tr')!;
    fireEvent.click(within(acmeRow).getByRole('button', { name: /stop/i }));
    fireEvent.click(screen.getByTestId('modal-cancel-button'));

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(orgsApi.stopWaitingAlerts).not.toHaveBeenCalled();
  });

  it('stops every org after confirming', async () => {
    listReturns([acme, globex], []);
    vi.mocked(orgsApi.stopAllWaitingAlerts).mockResolvedValueOnce(stopReturns(5));
    render(<WaitingAlertsSection />);

    await screen.findByText('Acme Co');
    fireEvent.click(screen.getByRole('button', { name: /stop all/i }));
    expect(screen.getByRole('dialog')).toHaveTextContent(/5 alerts/i);
    fireEvent.click(screen.getByTestId('modal-confirm-button'));

    await waitFor(() => expect(orgsApi.stopAllWaitingAlerts).toHaveBeenCalledTimes(1));
    expect(await screen.findByText(/stopped 5 alerts/i)).toBeInTheDocument();
    expect(await screen.findByText(/no alerts are waiting/i)).toBeInTheDocument();
    expect(orgsApi.stopWaitingAlerts).not.toHaveBeenCalled();
  });

  it('shows an error when a stop fails', async () => {
    listReturns([acme]);
    vi.mocked(orgsApi.stopWaitingAlerts).mockRejectedValueOnce(new Error('boom'));
    render(<WaitingAlertsSection />);

    const acmeRow = (await screen.findByText('Acme Co')).closest('tr')!;
    fireEvent.click(within(acmeRow).getByRole('button', { name: /stop/i }));
    fireEvent.click(screen.getByTestId('modal-confirm-button'));

    expect(await screen.findByRole('alert')).toBeInTheDocument();
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });
});
