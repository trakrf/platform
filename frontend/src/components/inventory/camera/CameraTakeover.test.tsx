import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { useUIStore } from '@/stores/uiStore';

const reads = vi.hoisted(() => ({
  value: {
    videoRef: { current: null },
    status: 'scanning',
    mirrored: false,
    lastRead: null as string | null,
    highlighted: false,
    failure: undefined as { title: string; detail: string } | undefined,
  },
}));
vi.mock('@/hooks/useCameraReads', () => ({
  CAMERA_HINT: 'Hold the barcode 15–25 cm (6–10 in) from the camera.',
  useCameraReads: () => reads.value,
}));

import { CameraTakeover } from './CameraTakeover';

const initial = { ...reads.value };
beforeEach(() => {
  reads.value = { ...initial };
  useUIStore.setState({ scanTabMode: 'camera', scanTabModeBeforeCamera: 'rfid' });
});
afterEach(cleanup);

const show = (muted = false, onToggleMute = vi.fn()) =>
  render(<CameraTakeover muted={muted} onToggleMute={onToggleMute} sheet={<div data-testid="the-sheet" />} />);

describe('CameraTakeover', () => {
  it('fills the screen with the camera, the hint and a focused X', () => {
    show();
    expect(screen.getByRole('dialog', { name: 'Camera scan' })).toBeInTheDocument();
    expect(screen.getByText('Camera')).toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveTextContent('Hold the barcode 15–25 cm (6–10 in) from the camera.');
    expect(screen.getByRole('button', { name: 'Leave camera' })).toHaveFocus();
    expect(screen.getByTestId('the-sheet')).toBeInTheDocument();
  });

  it('is not aria-modal, so the share and settings popups opened from it stay reachable', () => {
    show();
    expect(screen.getByRole('dialog', { name: 'Camera scan' })).not.toHaveAttribute('aria-modal');
  });

  it('shows the last read in place of the hint', () => {
    reads.value = { ...initial, lastRead: 'ABC' };
    show();
    expect(screen.getByRole('status')).toHaveTextContent('Last read: ABC');
  });

  it('lights the frame up on a read', () => {
    reads.value = { ...initial, highlighted: true };
    show();
    expect(screen.getByTestId('camera-frame')).toHaveAttribute('data-highlighted', 'true');
  });

  it('mute follows the sound setting', () => {
    const onToggleMute = vi.fn();
    show(false, onToggleMute);
    fireEvent.click(screen.getByRole('button', { name: 'Mute sound' }));
    expect(onToggleMute).toHaveBeenCalled();
    cleanup();
    show(true);
    expect(screen.getByRole('button', { name: 'Turn sound on' })).toBeInTheDocument();
  });

  it('X goes back to the mode used before Camera', () => {
    useUIStore.setState({ scanTabMode: 'camera', scanTabModeBeforeCamera: 'barcode' });
    show();
    fireEvent.click(screen.getByRole('button', { name: 'Leave camera' }));
    expect(useUIStore.getState().scanTabMode).toBe('barcode');
  });

  it('a blocked camera shows why, and X and the sheet still work', () => {
    reads.value = { ...initial, status: 'denied', failure: { title: 'Camera access is blocked', detail: 'Allow it.' } };
    show();
    expect(screen.getByRole('alert')).toHaveTextContent('Camera access is blocked');
    expect(screen.getByRole('button', { name: 'Leave camera' })).toBeInTheDocument();
    expect(screen.getByTestId('the-sheet')).toBeInTheDocument();
    expect(screen.queryByTestId('camera-frame')).not.toBeInTheDocument();
  });
});
