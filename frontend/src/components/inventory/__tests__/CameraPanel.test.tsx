import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, vi } from 'vitest';
import { render, screen, cleanup, act } from '@testing-library/react';
import type { CameraRead, CameraStatus } from '@/hooks/useCameraScanner';

const scanner = vi.hoisted(() => ({
  status: 'scanning' as CameraStatus,
  mirrored: false,
  onRead: undefined as ((read: CameraRead) => void) | undefined,
}));

vi.mock('@/hooks/useCameraScanner', () => ({
  useCameraScanner: (_ref: unknown, onRead: (read: CameraRead) => void) => {
    scanner.onRead = onRead;
    return { status: scanner.status, mirrored: scanner.mirrored };
  },
}));

import { CameraPanel } from '../CameraPanel';
import { routeBarcodeRead } from '@/lib/device/barcode-bridge';

vi.mock('@/lib/device/barcode-bridge', () => ({ routeBarcodeRead: vi.fn() }));

afterEach(() => {
  cleanup();
  scanner.status = 'scanning';
  scanner.mirrored = false;
});

describe('CameraPanel', () => {
  it('shows the viewfinder and a distance hint while scanning', () => {
    render(<CameraPanel />);
    expect(screen.getByTestId('camera-viewfinder')).toBeVisible();
    expect(screen.getByTestId('camera-panel')).toHaveTextContent(/15–25 cm/);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('sends reads through the barcode bridge', () => {
    render(<CameraPanel />);
    const read = { barcode: 'LABEL-1', symbology: 'Code 128' };
    act(() => scanner.onRead?.(read));
    expect(routeBarcodeRead).toHaveBeenCalledTimes(1);
    expect(routeBarcodeRead).toHaveBeenCalledWith(read);
  });

  it('hands reads to onRead instead of the barcode bridge when one is given', () => {
    vi.mocked(routeBarcodeRead).mockClear();
    const onRead = vi.fn(() => true);
    render(<CameraPanel onRead={onRead} />);
    const read = { barcode: 'LABEL-2', symbology: 'Code 128' };
    act(() => scanner.onRead?.(read));
    expect(onRead).toHaveBeenCalledTimes(1);
    expect(onRead).toHaveBeenCalledWith(read);
    expect(routeBarcodeRead).not.toHaveBeenCalled();
  });

  it('says so while the camera is starting', () => {
    scanner.status = 'starting';
    render(<CameraPanel />);
    expect(screen.getByText(/starting camera/i)).toBeInTheDocument();
  });

  it('mirrors the viewfinder for a front camera', () => {
    scanner.mirrored = true;
    render(<CameraPanel />);
    expect(screen.getByTestId('camera-viewfinder')).toHaveStyle({ transform: 'scaleX(-1)' });
  });

  it.each<[CameraStatus, RegExp]>([
    ['denied', /camera access is blocked/i],
    ['no-camera', /no camera found/i],
    ['unsupported', /not available in this browser/i],
    ['error', /could not start/i],
    ['scan-error', /scanning is not working/i],
  ])('explains the %s state and hides the viewfinder', (status, message) => {
    scanner.status = status;
    render(<CameraPanel />);
    expect(screen.getByRole('alert')).toHaveTextContent(message);
    expect(screen.getByTestId('camera-viewfinder')).not.toBeVisible();
  });
});
