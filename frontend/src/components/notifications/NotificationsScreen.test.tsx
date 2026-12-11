import type { ReactNode } from 'react';
import { render, screen, fireEvent, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import NotificationsScreen from './NotificationsScreen';
import { useNotificationAlerts } from '@/hooks/notifications/useNotificationAlerts';
import type { NotificationAlert } from '@/types/notifications';

vi.mock('@/hooks/notifications/useNotificationAlerts', () => ({
  useNotificationAlerts: vi.fn(),
}));
vi.mock('@/hooks/notifications', () => ({
  useNotificationRecipients: () => ({ recipients: [{ id: 5, name: 'Maria Nguyen' }] }),
}));
vi.mock('@/hooks/assets', () => ({
  useAssets: () => ({ assets: [{ id: 10, name: 'Blue Wind RV' }] }),
}));
vi.mock('@/stores', () => ({
  useUIStore: () => ({ setActiveTab: vi.fn() }),
}));
vi.mock('@/components/notifications/NotificationsGate', () => ({
  NotificationsGate: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock('@/components/notifications/AlertList', () => ({
  AlertList: ({ alerts }: { alerts: NotificationAlert[] }) => (
    <ul data-testid="alert-list">
      {alerts.map((a) => (
        <li key={a.id}>{a.asset_name}</li>
      ))}
    </ul>
  ),
}));
vi.mock('@/components/shared/pagination', () => ({
  PaginationControls: ({ currentPage, onNext }: { currentPage: number; onNext: () => void }) => (
    <div>
      <span data-testid="current-page">{currentPage}</span>
      <button type="button" onClick={onNext}>
        Next page
      </button>
    </div>
  ),
}));

const mockAlerts = vi.mocked(useNotificationAlerts);
const refetch = vi.fn();

const alert = { id: '1', asset_name: 'Blue Wind RV' } as NotificationAlert;

function returnAlerts(alerts: NotificationAlert[], total = alerts.length) {
  mockAlerts.mockImplementation((filters = {}) => ({
    alerts,
    total,
    page: filters.page ?? 1,
    perPage: filters.per_page ?? 20,
    isLoading: false,
    error: null,
    isFetching: false,
    refetch,
  }));
}

/** What axios throws: it always carries a message of its own. */
const httpError = (status: number, detail?: string) =>
  Object.assign(new Error(`Request failed with status code ${status}`), {
    response: { status, data: detail ? { error: { detail } } : '' },
  });

function failAlerts(error: unknown, alerts: NotificationAlert[] = [], total = alerts.length) {
  mockAlerts.mockImplementation((filters = {}) => ({
    alerts,
    total,
    page: filters.page ?? 1,
    perPage: filters.per_page ?? 20,
    isLoading: false,
    error,
    isFetching: false,
    refetch,
  }));
}

const lastCall = () => mockAlerts.mock.calls[mockAlerts.mock.calls.length - 1][0];

describe('NotificationsScreen', () => {
  beforeEach(() => {
    mockAlerts.mockReset();
    refetch.mockReset();
  });

  it('renders the alert list with filters above it', () => {
    returnAlerts([alert], 45);
    render(<NotificationsScreen />);

    expect(screen.getByTestId('alert-filter-asset')).toBeInTheDocument();
    expect(screen.getByTestId('alert-list')).toHaveTextContent('Blue Wind RV');
    expect(lastCall()).toEqual({ page: 1, per_page: 20 });
  });

  it('shows the generic empty state when there are no alerts and no filters', () => {
    returnAlerts([]);
    render(<NotificationsScreen />);

    expect(screen.getByText('No alerts yet')).toBeInTheDocument();
    expect(screen.queryByTestId('alerts-no-match')).not.toBeInTheDocument();
  });

  it('shows the server detail when the load error carries one', () => {
    failAlerts(httpError(400, 'to must not be earlier than from'));
    render(<NotificationsScreen />);

    expect(screen.getByRole('alert')).toHaveTextContent('to must not be earlier than from');
  });

  it.each([
    ['a server error with no detail', httpError(503)],
    ['a dropped connection', new Error('Network Error')],
  ])('says the alerts failed to load, not that there are none, after %s', (_, error) => {
    failAlerts(error);
    render(<NotificationsScreen />);

    expect(screen.getByRole('alert')).toHaveTextContent('Failed to load alerts');
    expect(screen.getByRole('alert')).not.toHaveTextContent(error.message);
    expect(screen.queryByText('No alerts yet')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(refetch).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('button', { name: 'Back to page 1' })).not.toBeInTheDocument();
  });

  it('offers a way back when a later page fails to load', () => {
    returnAlerts([alert], 45);
    render(<NotificationsScreen />);
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
    expect(lastCall()).toMatchObject({ page: 2 });

    failAlerts(httpError(500));
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
    expect(lastCall()).toMatchObject({ page: 3 });
    returnAlerts([alert], 45);
    fireEvent.click(screen.getByRole('button', { name: 'Back to page 1' }));
    expect(lastCall()).toMatchObject({ page: 1 });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('keeps alerts already loaded when a refresh fails', () => {
    failAlerts(httpError(502), [alert]);
    render(<NotificationsScreen />);

    expect(screen.getByTestId('alert-list')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('shows a no-match state with a clear action when filters exclude everything', () => {
    returnAlerts([alert]);
    render(<NotificationsScreen />);

    returnAlerts([]);
    fireEvent.change(screen.getByTestId('alert-filter-channel'), { target: { value: 'sms' } });

    expect(screen.getByTestId('alerts-no-match')).toHaveTextContent(
      'No alerts match these filters.'
    );
    expect(screen.queryByText('No alerts yet')).not.toBeInTheDocument();
    expect(lastCall()).toMatchObject({ channel: 'sms' });

    returnAlerts([alert]);
    fireEvent.click(
      within(screen.getByTestId('alerts-no-match')).getByRole('button', { name: 'Clear filters' })
    );
    expect(lastCall()).toEqual({ page: 1, per_page: 20 });
    expect(screen.getByTestId('alert-list')).toBeInTheDocument();
  });

  it('resets to page 1 when a filter changes', () => {
    returnAlerts([alert], 45);
    render(<NotificationsScreen />);

    fireEvent.click(screen.getByRole('button', { name: 'Next page' }));
    expect(screen.getByTestId('current-page')).toHaveTextContent('2');
    expect(lastCall()).toMatchObject({ page: 2 });

    fireEvent.change(screen.getByTestId('alert-filter-asset'), { target: { value: '10' } });
    expect(screen.getByTestId('current-page')).toHaveTextContent('1');
    expect(lastCall()).toEqual({ asset_id: 10, page: 1, per_page: 20 });
  });
});
