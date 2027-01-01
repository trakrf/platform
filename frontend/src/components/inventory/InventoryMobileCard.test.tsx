import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeEach } from 'vitest';
import { render, screen, fireEvent, cleanup, act } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { InventoryMobileCard } from './InventoryMobileCard';
import type { TagInfo } from '@/stores/tagStore';
import { useAuthStore } from '@/stores/authStore';

function renderWithQueryClient(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

describe('InventoryMobileCard - creating an asset from a scanned tag', () => {
  const unassignedTag: TagInfo = {
    epc: '000000000000000000010018',
    displayEpc: '10018',
    count: 5,
    timestamp: Date.now(),
    rssi: -45,
    reconciled: true,
    assetId: null,
    assetName: null,
  };

  // Creating and editing assets needs a login.
  beforeEach(() => {
    useAuthStore.setState({ isAuthenticated: true, isResumingSession: false });
    sessionStorage.clear();
  });

  afterEach(() => {
    cleanup();
  });

  it('opens create mode with the scanned tag attached and Asset ID left empty', () => {
    renderWithQueryClient(<InventoryMobileCard tag={unassignedTag} hasReconciliation={true} />);

    fireEvent.click(screen.getByTitle('Create Asset'));

    expect(screen.getByText('Create New Asset')).toBeInTheDocument();
    const identifierInput = screen.getByLabelText(/Asset ID/) as HTMLInputElement;
    expect(identifierInput.value).toBe('');
    const [tagInput] = screen.getAllByPlaceholderText('Enter tag number...') as HTMLInputElement[];
    expect(tagInput.value).toBe(unassignedTag.epc);
  });

  it('sends someone who is signed out to log in, and back here after', () => {
    useAuthStore.setState({ isAuthenticated: false });
    window.location.hash = '#scan';
    renderWithQueryClient(<InventoryMobileCard tag={unassignedTag} hasReconciliation={true} />);

    fireEvent.click(screen.getByTitle('Create Asset'));

    expect(screen.queryByText('Create New Asset')).not.toBeInTheDocument();
    expect(window.location.hash).toBe('#login');
    expect(sessionStorage.getItem('redirectAfterLogin')).toBe('scan');
  });

  it('while a stored session is being resumed, does not send them to log in', () => {
    useAuthStore.setState({ isAuthenticated: false, isResumingSession: true });
    window.location.hash = '#scan';
    renderWithQueryClient(<InventoryMobileCard tag={unassignedTag} hasReconciliation={true} />);

    const button = screen.getByTitle('Create Asset');
    expect(button).toBeDisabled();
    fireEvent.click(button);

    expect(window.location.hash).toBe('#scan');
  });

  it('closes the asset form when the session ends while it is open', async () => {
    renderWithQueryClient(<InventoryMobileCard tag={unassignedTag} hasReconciliation={true} />);
    fireEvent.click(screen.getByTitle('Create Asset'));
    expect(screen.getByText('Create New Asset')).toBeInTheDocument();

    act(() => useAuthStore.setState({ isAuthenticated: false }));

    expect(screen.queryByText('Create New Asset')).not.toBeInTheDocument();
  });
});

describe('InventoryMobileCard - the New marker', () => {
  const base: TagInfo = {
    epc: '000000000000000000010099',
    displayEpc: '10099',
    count: 1,
    timestamp: Date.now(),
    rssi: -50,
    source: 'rfid',
    type: 'unknown',
  };

  afterEach(() => cleanup());

  it('marks a tag that just appeared', () => {
    renderWithQueryClient(<InventoryMobileCard tag={{ ...base, firstSeenTime: Date.now() }} hasReconciliation={false} />);
    expect(screen.getByText('New')).toBeInTheDocument();
  });

  it('does not mark a tag first seen a while ago', () => {
    renderWithQueryClient(<InventoryMobileCard tag={{ ...base, firstSeenTime: Date.now() - 60_000 }} hasReconciliation={false} />);
    expect(screen.queryByText('New')).not.toBeInTheDocument();
  });
});
