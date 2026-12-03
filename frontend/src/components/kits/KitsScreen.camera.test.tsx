import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeEach, vi } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import KitsScreen from './KitsScreen';
import { useKitStore } from '@/stores/kitStore';
import { useDeviceStore } from '@/stores/deviceStore';
import { ReaderState } from '@/worker/types/reader';

// The workspace hits org-scoped APIs; these tests are about the header row.
vi.mock('./KitWorkspace', () => ({ default: () => <div data-testid="kit-workspace" /> }));

/**
 * TRA-1333: Camera mode reads through the device camera, so on Kits it must
 * not ask for a reader — no (Re)connect button, no "Setting up … mode" spinner.
 */
describe('KitsScreen in Camera mode (TRA-1333)', () => {
  beforeEach(() => {
    useKitStore.setState({ scanMode: 'camera' });
    useDeviceStore.setState({ readerState: ReaderState.DISCONNECTED, scanButtonActive: false });
  });

  afterEach(() => {
    cleanup();
    useKitStore.setState({ scanMode: 'rfid' });
  });

  it('shows no connect prompt with no reader connected', () => {
    render(<KitsScreen />);
    expect(screen.queryByRole('button', { name: /connect/i })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^(start|stop)$/i })).not.toBeInTheDocument();
  });

  it('shows no configuration spinner while a reader is busy', () => {
    useDeviceStore.setState({ readerState: ReaderState.BUSY });
    render(<KitsScreen />);
    expect(screen.queryByText(/setting up/i)).not.toBeInTheDocument();
  });

  it('shows the camera panel', () => {
    render(<KitsScreen />);
    expect(screen.getByTestId('camera-panel')).toBeInTheDocument();
  });

  it('still shows the connect prompt in RFID mode', () => {
    useKitStore.setState({ scanMode: 'rfid' });
    render(<KitsScreen />);
    expect(screen.getByRole('button', { name: /connect/i })).toBeInTheDocument();
    expect(screen.queryByTestId('camera-panel')).not.toBeInTheDocument();
  });
});
