import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import { InventoryHeader } from '../InventoryHeader';
import { useUIStore } from '@/stores/uiStore';
import { useDeviceStore } from '@/stores/deviceStore';

const noop = () => {};
const props = {
  filteredCount: 0,
  totalCount: 0,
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
    useDeviceStore.setState({ scanButtonActive: false });
  });

  afterEach(() => {
    cleanup();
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
    expect(screen.getAllByTitle('Start Scanning').length).toBeGreaterThan(0);
  });
});
