// One printed label, read once by the phone camera and once by the CS108 sled,
// is one item on the Scan screen whether or not leading zeros are shown.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook, waitFor } from '@testing-library/react';
import type { RefObject } from 'react';

const detect = vi.fn();

vi.mock('@sentry/react', () => ({ captureException: vi.fn() }));
vi.mock('@/lib/camera/zxing', () => ({
  loadBarcodeDetector: vi.fn(async () => ({
    BarcodeDetector: class {
      detect = detect;
    },
  })),
}));

import { useCameraScanner } from './useCameraScanner';
import { routeBarcodeRead } from '@/lib/device/barcode-bridge';
import { parseBarcodeData } from '@/worker/cs108/barcode/parser';
import { useTagStore } from '@/stores/tagStore';
import { useBarcodeStore } from '@/stores/barcodeStore';
import { useUIStore } from '@/stores/uiStore';
import { useSettingsStore } from '@/stores/settingsStore';

// The label printed `0 24600 01707 7`: the decoder returns it as EAN-13 with
// an extra zero, the sled as the 12 UPC-A digits.
const CAMERA_RAW = '0024600017077';
const SLED_BYTES = new TextEncoder().encode('024600017077\r');

function fakeVideo(): RefObject<HTMLVideoElement> {
  const video = document.createElement('video');
  Object.defineProperty(video, 'readyState', { value: 4 });
  video.play = vi.fn(async () => {});
  return { current: video };
}

beforeEach(() => {
  const track = { stop: vi.fn(), getSettings: () => ({ facingMode: 'environment' }) };
  const stream = { getTracks: () => [track], getVideoTracks: () => [track] };
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: { getUserMedia: vi.fn(async () => stream) },
  });
  detect.mockReset().mockResolvedValue([]);
  useTagStore.setState({ tags: [], _lookupQueue: new Set(), _lookupTimer: null });
  useBarcodeStore.getState().clearBarcodes();
  useUIStore.setState({ activeTab: 'scan', scanTabMode: 'camera' });
});

afterEach(() => {
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: undefined });
});

describe('a camera read and a sled read of one label', () => {
  it.each([true, false])('are one row with leading zeros shown: %s', async (show) => {
    useSettingsStore.setState({ showLeadingZeros: show });
    detect.mockResolvedValueOnce([{ rawValue: CAMERA_RAW, format: 'ean_13' }]);

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, routeBarcodeRead));
    await waitFor(() => expect(useTagStore.getState().tags).toHaveLength(1));
    routeBarcodeRead({ barcode: parseBarcodeData(SLED_BYTES).data, symbology: 'EAN/UPC' });

    const { tags } = useTagStore.getState();
    expect(tags).toHaveLength(1);
    expect(tags[0].count).toBe(2);
    expect(tags[0].epc).toBe('24600017077');
  });
});
