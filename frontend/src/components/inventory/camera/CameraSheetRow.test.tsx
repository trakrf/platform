import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { CameraSheetRow } from './CameraSheetRow';
import type { TagInfo } from '@/stores/tagStore';
import { useAuthStore } from '@/stores/authStore';

function renderRow(tag: TagInfo, hasReconciliation = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <CameraSheetRow tag={tag} hasReconciliation={hasReconciliation} />
    </QueryClientProvider>,
  );
}

const base: TagInfo = {
  epc: 'ABC-123',
  displayEpc: 'ABC-123',
  count: 1,
  timestamp: Date.now(),
  source: 'barcode',
  assetId: null,
  assetName: null,
};

beforeEach(() => {
  useAuthStore.setState({ isAuthenticated: true, isResumingSession: false });
  sessionStorage.clear();
});
afterEach(cleanup);

describe('CameraSheetRow', () => {
  it('shows the asset name as a link with the ID under it', () => {
    renderRow({ ...base, assetId: 7, assetName: 'Drill 7' });
    expect(screen.getByRole('button', { name: 'Drill 7' })).toBeInTheDocument();
    expect(screen.getByText('ABC-123')).toBeInTheDocument();
  });

  it('shows the raw value without a name', () => {
    renderRow(base);
    expect(screen.getByTestId('tag-ABC-123')).toHaveTextContent('ABC-123');
    expect(screen.queryByRole('button', { name: 'Drill 7' })).not.toBeInTheDocument();
  });

  it('marks camera and sled reads as Barcode', () => {
    renderRow(base);
    expect(screen.getByText('Barcode')).toBeInTheDocument();
  });

  it('shows Found, Missing or Extra only with a CSV', () => {
    renderRow({ ...base, reconciled: true });
    expect(screen.queryByText('Found')).not.toBeInTheDocument();
    cleanup();
    renderRow({ ...base, reconciled: true }, true);
    expect(screen.getByText('Found')).toBeInTheDocument();
    cleanup();
    renderRow({ ...base, reconciled: false }, true);
    expect(screen.getByText('Missing')).toBeInTheDocument();
    cleanup();
    renderRow({ ...base, reconciled: null }, true);
    expect(screen.getByText('Extra')).toBeInTheDocument();
  });

  it('Locate opens Locate for the full value', () => {
    window.location.hash = '#scan';
    renderRow(base);
    fireEvent.click(screen.getByRole('button', { name: 'Locate' }));
    expect(window.location.hash).toBe('#locate?epc=ABC-123');
  });

  it('Link to an asset sends someone signed out to log in', () => {
    useAuthStore.setState({ isAuthenticated: false });
    window.location.hash = '#scan';
    renderRow(base);
    fireEvent.click(screen.getByRole('button', { name: 'Link to an asset' }));
    expect(window.location.hash).toBe('#login');
    expect(sessionStorage.getItem('redirectAfterLogin')).toBe('scan');
  });

  it('Edit asset for a linked read', () => {
    renderRow({ ...base, assetId: 7, assetName: 'Drill 7' });
    expect(screen.getByRole('button', { name: 'Edit asset' })).toBeInTheDocument();
  });
});
