import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { InventoryStats } from '../InventoryStats';

const baseStats = {
  found: 2,
  missing: 1,
  notListed: 3,
  totalScanned: 6,
  saveable: 4,
  hasReconciliation: true,
};

function renderStats(overrides: Partial<typeof baseStats> = {}, activeFilters = new Set<string>()) {
  const onToggleFilter = vi.fn();
  const onClearFilters = vi.fn();
  render(
    <InventoryStats
      stats={{ ...baseStats, ...overrides }}
      activeFilters={activeFilters}
      onToggleFilter={onToggleFilter}
      onClearFilters={onClearFilters}
    />,
  );
  return { onToggleFilter, onClearFilters };
}

const tile = (name: string) => screen.getByRole('button', { name: new RegExp(`^${name}`) });

afterEach(() => cleanup());

describe('InventoryStats', () => {
  it('shows all five tiles in All reads → Assets → Found → Missing → Extra order when reconciling', () => {
    renderStats();
    const labels = screen.getAllByRole('button').map((b) => b.textContent?.replace(/\d.*$/, ''));
    expect(labels).toEqual(['All reads', 'Assets', 'Found', 'Missing', 'Extra']);
  });

  it('shows each count in its tile', () => {
    renderStats();
    expect(tile('All reads')).toHaveTextContent('6');
    expect(tile('Assets')).toHaveTextContent('4');
    expect(tile('Found')).toHaveTextContent('2');
    expect(tile('Missing')).toHaveTextContent('1');
    expect(tile('Extra')).toHaveTextContent('3');
  });

  it('hides Found/Missing/Extra when there is no reconciliation', () => {
    renderStats({ hasReconciliation: false });
    expect(tile('All reads')).toBeInTheDocument();
    expect(tile('Assets')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Found/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Missing/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^Extra/ })).not.toBeInTheDocument();
  });

  it('keeps All reads and Assets off phones while reconciling, so the three CSV tiles fit', () => {
    renderStats();
    expect(tile('All reads')).toHaveClass('hidden', 'md:block');
    expect(tile('Assets')).toHaveClass('hidden', 'md:block');
    expect(tile('Found')).not.toHaveClass('hidden');
  });

  it('uses the renamed labels (no legacy copy)', () => {
    renderStats();
    expect(screen.queryByText('Total Scanned')).not.toBeInTheDocument();
    expect(screen.queryByText('Saveable')).not.toBeInTheDocument();
    expect(screen.queryByText('Not Listed')).not.toBeInTheDocument();
  });

  it('Assets tile toggles the Assets filter', () => {
    const { onToggleFilter } = renderStats();
    fireEvent.click(tile('Assets'));
    expect(onToggleFilter).toHaveBeenCalledWith('Assets');
  });

  it('Assets tile reflects active filter via aria-pressed', () => {
    renderStats({}, new Set(['Assets']));
    expect(tile('Assets')).toHaveAttribute('aria-pressed', 'true');
    expect(tile('All reads')).toHaveAttribute('aria-pressed', 'false');
  });

  it('Extra tile keeps the internal Not Listed filter key', () => {
    const { onToggleFilter } = renderStats();
    fireEvent.click(tile('Extra'));
    expect(onToggleFilter).toHaveBeenCalledWith('Not Listed');
  });

  it('All reads tile clears all filters', () => {
    const { onClearFilters } = renderStats();
    fireEvent.click(tile('All reads'));
    expect(onClearFilters).toHaveBeenCalled();
  });

  it('names the active filter for phones, where the All reads tile is hidden', () => {
    renderStats({}, new Set(['Missing']));
    expect(screen.getByText(/^Showing/)).toHaveTextContent('Showing Missing');
  });

  it('offers Show all on phones, so a filter whose tile is hidden there can still be cleared', () => {
    const { onClearFilters } = renderStats({}, new Set(['Assets']));
    fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
    expect(onClearFilters).toHaveBeenCalled();
  });
});
