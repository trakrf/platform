import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { render, screen, cleanup, fireEvent } from '@testing-library/react';
import { InventoryHeader } from '../InventoryHeader';
import { useUIStore } from '@/stores/uiStore';
import { useDeviceStore } from '@/stores/deviceStore';
import { stubViewportWidth } from '@test-utils/viewport';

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
  hasItems: false,
  readerState: 'Disconnected',
  onOpenSettings: noop,
  onSave: noop,
  isSaveDisabled: true,
  saveableCount: 0,
  saveTitle: '',
};

/**
 * TRA-1333: the Start/Stop button drives a reader round. In Camera mode there
 * is no round to start, so the header must not offer it.
 */
describe('InventoryHeader in Camera mode (TRA-1333)', () => {
  beforeEach(() => {
    // Desktop width, where Start sits in this toolbar (phones have it in the bottom bar).
    stubViewportWidth(1280);
    useDeviceStore.setState({ scanButtonActive: false });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    useUIStore.setState({ scanTabMode: 'rfid' });
  });

  it('hides the Start/Stop scanning button', () => {
    useUIStore.setState({ scanTabMode: 'camera' });
    render(<InventoryHeader {...props} />);
    expect(screen.queryByTitle(/start scanning|stop scanning/i)).not.toBeInTheDocument();
  });

  it('still shows the Start scanning button in RFID mode', () => {
    useUIStore.setState({ scanTabMode: 'rfid' });
    render(<InventoryHeader {...props} />);
    expect(screen.getByTitle('Start Scanning')).toBeInTheDocument();
  });
});

describe('InventoryHeader phone search', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it('closes and clears the search when the Search button is tapped again', () => {
    stubViewportWidth(400);
    const onSearchChange = vi.fn();
    render(<InventoryHeader {...props} searchTerm="3F" onSearchChange={onSearchChange} />);
    expect(screen.getByPlaceholderText('Search by ID...')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Search' }));
    expect(onSearchChange).toHaveBeenCalledWith('');
  });
});
