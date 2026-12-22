import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, act, waitFor } from '@testing-library/react';
import type { CameraRead, CameraStatus } from '@/hooks/useCameraScanner';
import type { Asset } from '@/types/assets';

const scanner = vi.hoisted(() => ({
  status: 'scanning' as CameraStatus,
  onRead: undefined as ((read: CameraRead) => void) | undefined,
}));

vi.mock('@/hooks/useCameraScanner', () => ({
  useCameraScanner: (_ref: unknown, onRead: (read: CameraRead) => void) => {
    scanner.onRead = onRead;
    return { status: scanner.status, mirrored: false };
  },
}));
vi.mock('@/lib/tags/conflictCheck');
vi.mock('@/lib/device/barcode-bridge', () => ({ routeBarcodeRead: vi.fn() }));

import { AssetForm } from './AssetForm';
import { checkTagConflict } from '@/lib/tags/conflictCheck';
import { routeBarcodeRead } from '@/lib/device/barcode-bridge';

const read = (barcode: string) =>
  act(() => scanner.onRead?.({ barcode, symbology: 'Code 128' }));

const tagFields = () => screen.getAllByPlaceholderText('Enter tag number...');

const openCamera = () => fireEvent.click(screen.getByRole('button', { name: /^camera$/i }));

const asset: Asset = {
  id: 7,
  org_id: 1,
  external_key: 'LAP-007',
  name: 'Laptop 7',
  type: 'device',
  description: '',
  valid_from: '2024-01-01T00:00:00Z',
  valid_to: null,
  metadata: {},
  is_active: true,
  created_at: '2024-01-01T00:00:00Z',
  updated_at: '2024-01-01T00:00:00Z',
  deleted_at: null,
  tags: [{ id: 11, type: 'rfid', value: 'E2800000AAAA' }],
} as unknown as Asset;

describe('AssetForm - camera scanning', () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
    scanner.onRead = undefined;
  });

  it('offers the camera without a reader connected', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    expect(screen.getByRole('button', { name: /^camera$/i })).toBeEnabled();
    expect(screen.queryByTestId('camera-viewfinder')).not.toBeInTheDocument();
  });

  it('opens the viewfinder in the form, and Close turns it off', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    expect(screen.getByTestId('camera-viewfinder')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /close camera/i }));
    expect(screen.queryByTestId('camera-viewfinder')).not.toBeInTheDocument();
  });

  it('fills the blank tag row with the first read and closes the camera', async () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    read('024600017077');

    expect(tagFields()).toHaveLength(1);
    expect(tagFields()[0]).toHaveValue('024600017077');
    expect(screen.queryByTestId('camera-viewfinder')).not.toBeInTheDocument();
    await waitFor(() => expect(checkTagConflict).toHaveBeenCalledWith('024600017077', undefined));
  });

  it('keeps the read out of the barcode store, so a reader scan cannot take it too', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    read('024600017077');
    expect(routeBarcodeRead).not.toHaveBeenCalled();
  });

  it('adds a new row when no row is blank', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.change(tagFields()[0], { target: { value: 'TYPED-1' } });
    openCamera();
    read('SCANNED-2');

    expect(tagFields().map((f) => (f as HTMLInputElement).value)).toEqual(['TYPED-1', 'SCANNED-2']);
  });

  it('fills the blank row in edit mode, not the saved tag', () => {
    render(<AssetForm mode="edit" asset={asset} onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    read('SCANNED-3');

    expect(screen.getByText('E2800000AAAA')).toBeInTheDocument();
    expect(screen.getByDisplayValue('SCANNED-3')).toBeInTheDocument();
    expect(screen.queryByTestId('camera-viewfinder')).not.toBeInTheDocument();
  });

  it('refuses a read already in the list and keeps the camera open for another', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.change(tagFields()[0], { target: { value: 'SAME-1' } });
    openCamera();
    read('SAME-1');

    expect(tagFields()).toHaveLength(1);
    expect(screen.getByTestId('camera-viewfinder')).toBeInTheDocument();
    // No success feedback for it: no highlight and no last read.
    expect(screen.queryByTestId('camera-read-highlight')).not.toBeInTheDocument();
    expect(screen.getByTestId('camera-panel')).not.toHaveTextContent('Last read');
  });

  it('places only the first of two labels read in the same frame', async () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    act(() => {
      scanner.onRead?.({ barcode: 'FIRST-1', symbology: 'Code 128' });
      scanner.onRead?.({ barcode: 'SECOND-2', symbology: 'Code 128' });
    });

    expect(tagFields().map((f) => (f as HTMLInputElement).value)).toEqual(['FIRST-1']);
    expect(screen.queryByTestId('camera-viewfinder')).not.toBeInTheDocument();
    await waitFor(() => expect(checkTagConflict).toHaveBeenCalledWith('FIRST-1', undefined));
    expect(checkTagConflict).not.toHaveBeenCalledWith('SECOND-2', undefined);
  });

  it('keeps a tag typed after the camera took its read handler', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    // The scanner can call the handler from an earlier render.
    const earlierHandler = scanner.onRead;
    fireEvent.change(tagFields()[0], { target: { value: 'TYPED-1' } });
    act(() => {
      earlierHandler?.({ barcode: 'SCANNED-2', symbology: 'Code 128' });
    });

    expect(tagFields().map((f) => (f as HTMLInputElement).value)).toEqual(['TYPED-1', 'SCANNED-2']);
  });

  it('takes one read again after the camera is opened again', () => {
    render(<AssetForm mode="create" onSubmit={vi.fn()} onCancel={vi.fn()} />);
    openCamera();
    read('FIRST-1');
    openCamera();
    read('SECOND-2');

    expect(tagFields().map((f) => (f as HTMLInputElement).value)).toEqual(['FIRST-1', 'SECOND-2']);
  });

  it('saves the asset with the scanned tag', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    render(<AssetForm mode="create" onSubmit={onSubmit} onCancel={vi.fn()} />);
    fireEvent.change(screen.getByLabelText(/Asset ID/), { target: { value: 'CAM-001' } });
    fireEvent.change(screen.getByLabelText(/Name/), { target: { value: 'Camera asset' } });
    openCamera();
    read('024600017077');

    fireEvent.click(screen.getByRole('button', { name: /Create Asset/ }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].tags).toEqual([{ type: 'rfid', value: '024600017077' }]);
  });
});
