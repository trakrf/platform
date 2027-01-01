import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { render, screen, cleanup, fireEvent, within } from '@testing-library/react';
import { InventoryHeader } from '../InventoryHeader';
import { useTagStore } from '@/stores';
import { stubViewport } from '@test-utils/viewport';

const noop = () => {};
const props = {
  searchTerm: '',
  onSearchChange: noop,
  onUploadCSV: noop,
  onClearInventory: noop,
  onToggleAudio: noop,
  isAudioEnabled: true,
  isProcessingCSV: false,
  onShareFormatSelect: noop,
  hasItems: true,
  readerState: 'Disconnected',
  onOpenSettings: noop,
  onSave: noop,
  isSaveDisabled: true,
  saveableCount: 0,
  saveTitle: '',
  status: <div>CSV progress</div>,
  counts: <div>Count tiles</div>,
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('InventoryHeader on a short screen', () => {
  it('pins only the first row on a phone held sideways, so the list keeps room', () => {
    stubViewport(844, 390);
    render(<InventoryHeader {...props} />);
    const pinned = screen.getByTestId('scan-toolbar');
    expect(within(pinned).getByRole('button', { name: 'More actions' })).toBeInTheDocument();
    expect(within(pinned).queryByText('Count tiles')).not.toBeInTheDocument();
    expect(within(pinned).queryByText('CSV progress')).not.toBeInTheDocument();
    expect(screen.getByText('Count tiles')).toBeInTheDocument();
    expect(screen.getByText('CSV progress')).toBeInTheDocument();
  });

  it('pins the whole toolbar on a screen of ordinary height', () => {
    stubViewport(844, 900);
    render(<InventoryHeader {...props} />);
    const pinned = screen.getByTestId('scan-toolbar');
    expect(within(pinned).getByText('Count tiles')).toBeInTheDocument();
    expect(within(pinned).getByText('CSV progress')).toBeInTheDocument();
  });
});

describe('InventoryHeader phone search box', () => {
  it('stays open when its text is deleted, so typing is not cut off', () => {
    stubViewport(400);
    // Typed on a wide screen, then turned to portrait: the box shows because it has text.
    const { rerender } = render(<InventoryHeader {...props} searchTerm="3F" />);
    const box = screen.getByPlaceholderText('Search by ID...');
    box.focus();
    rerender(<InventoryHeader {...props} searchTerm="" />);
    expect(screen.getByPlaceholderText('Search by ID...')).toBe(box);
    expect(box).toHaveFocus();
  });
});

describe('InventoryHeader phone rows per page', () => {
  beforeEach(() => {
    useTagStore.getState().setPageSize(10);
  });

  it('sets the page size from the ⋯ menu', () => {
    stubViewport(400);
    render(<InventoryHeader {...props} />);
    fireEvent.click(screen.getByRole('button', { name: 'More actions' }));
    fireEvent.click(screen.getByRole('menuitem', { name: /100 rows per page/ }));
    expect(useTagStore.getState().pageSize).toBe(100);
  });

  it('leaves the page size to the pager below the list on a wide screen', () => {
    stubViewport(1280);
    render(<InventoryHeader {...props} />);
    fireEvent.click(screen.getByRole('button', { name: 'More actions' }));
    expect(screen.queryByRole('menuitem', { name: /rows per page/ })).not.toBeInTheDocument();
  });
});
