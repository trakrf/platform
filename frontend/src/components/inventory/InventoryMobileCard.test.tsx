import '@testing-library/jest-dom';
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { InventoryMobileCard } from './InventoryMobileCard';
import type { TagInfo } from '@/stores/tagStore';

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
});
