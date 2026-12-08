import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook, waitFor, act } from '@testing-library/react';
import type { RefObject } from 'react';

const detect = vi.fn();
const detectorCtor = vi.fn();

vi.mock('@/lib/camera/zxing', () => ({
  loadBarcodeDetector: vi.fn(async () => ({
    BarcodeDetector: class {
      constructor(opts: unknown) {
        detectorCtor(opts);
      }
      detect = detect;
    },
  })),
}));

import { useCameraScanner, classifyCameraError } from './useCameraScanner';

function fakeStream(facingMode?: string) {
  const track = { stop: vi.fn(), getSettings: () => ({ facingMode }) };
  return {
    track,
    stream: {
      getTracks: () => [track],
      getVideoTracks: () => [track],
    } as unknown as MediaStream,
  };
}

function fakeVideo(): RefObject<HTMLVideoElement> {
  const video = document.createElement('video');
  Object.defineProperty(video, 'readyState', { value: 4 });
  video.play = vi.fn(async () => {});
  return { current: video };
}

function domError(name: string) {
  return Object.assign(new Error(name), { name });
}

let getUserMedia: ReturnType<typeof vi.fn>;

beforeEach(() => {
  detect.mockReset().mockResolvedValue([]);
  detectorCtor.mockReset();
  getUserMedia = vi.fn();
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: { getUserMedia },
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: undefined });
});

describe('useCameraScanner', () => {
  it('asks for the rear camera and starts scanning', async () => {
    const { stream } = fakeStream('environment');
    getUserMedia.mockResolvedValue(stream);
    const ref = fakeVideo();

    const { result } = renderHook(() => useCameraScanner(ref, vi.fn()));

    await waitFor(() => expect(result.current.status).toBe('scanning'));
    expect(getUserMedia).toHaveBeenCalledWith({
      video: { facingMode: { ideal: 'environment' } },
      audio: false,
    });
    expect(ref.current!.srcObject).toBe(stream);
    expect(result.current.mirrored).toBe(false);
    expect(detectorCtor).toHaveBeenCalledWith({
      formats: expect.arrayContaining(['code_128', 'qr_code', 'data_matrix', 'ean_13']),
    });
  });

  it('mirrors a camera that is not rear-facing', async () => {
    getUserMedia.mockResolvedValue(fakeStream(undefined).stream);
    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe('scanning'));
    expect(result.current.mirrored).toBe(true);
  });

  it('reports a decoded barcode with the sled symbology name', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect.mockResolvedValueOnce([{ rawValue: 'ABC-123', format: 'code_128' }]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() =>
      expect(onRead).toHaveBeenCalledWith({ barcode: 'ABC-123', symbology: 'Code 128' }),
    );
  });

  it('reports every decode of a label held in view', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect.mockResolvedValue([{ rawValue: 'QR-1', format: 'qr_code' }]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(onRead.mock.calls.length).toBeGreaterThanOrEqual(3));
    expect(onRead).toHaveBeenLastCalledWith({ barcode: 'QR-1', symbology: 'QR Code' });
  });

  it('reports every barcode in a frame', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect.mockResolvedValueOnce([
      { rawValue: 'A', format: 'code_128' },
      { rawValue: '', format: 'qr_code' },
      { rawValue: 'B', format: 'data_matrix' },
    ]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(onRead).toHaveBeenCalledTimes(2));
    expect(onRead).toHaveBeenNthCalledWith(1, { barcode: 'A', symbology: 'Code 128' });
    expect(onRead).toHaveBeenNthCalledWith(2, { barcode: 'B', symbology: 'Data Matrix' });
  });

  it('keeps scanning when a frame fails to decode', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect
      .mockRejectedValueOnce(new Error('bad frame'))
      .mockResolvedValueOnce([{ rawValue: '0123456789012', format: 'ean_13' }]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() =>
      expect(onRead).toHaveBeenCalledWith({ barcode: '0123456789012', symbology: 'EAN/UPC' }),
    );
  });

  it('stops every track and clears the video on unmount', async () => {
    const { stream, track } = fakeStream('environment');
    getUserMedia.mockResolvedValue(stream);
    const ref = fakeVideo();

    const { result, unmount } = renderHook(() => useCameraScanner(ref, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe('scanning'));
    unmount();

    expect(track.stop).toHaveBeenCalled();
    expect(ref.current!.srcObject).toBeNull();
  });

  it('stops a stream that opens after unmount', async () => {
    const { stream, track } = fakeStream('environment');
    let resolve!: (s: MediaStream) => void;
    getUserMedia.mockReturnValue(new Promise<MediaStream>((r) => (resolve = r)));

    const video = fakeVideo();
    const { unmount } = renderHook(() => useCameraScanner(video, vi.fn()));
    unmount();
    await act(async () => resolve(stream));

    expect(track.stop).toHaveBeenCalled();
  });

  it('stops the camera while the page is hidden and restarts it after', async () => {
    const first = fakeStream('environment');
    const second = fakeStream('environment');
    getUserMedia.mockResolvedValueOnce(first.stream).mockResolvedValueOnce(second.stream);
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);

    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe('scanning'));

    hidden = true;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    expect(first.track.stop).toHaveBeenCalled();

    hidden = false;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await waitFor(() => expect(getUserMedia).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(result.current.status).toBe('scanning'));
  });

  it.each([
    ['NotAllowedError', 'denied'],
    ['NotFoundError', 'no-camera'],
    ['NotReadableError', 'error'],
  ])('maps %s to %s', async (name, status) => {
    getUserMedia.mockRejectedValue(domError(name));
    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe(status));
  });

  it('is unsupported without getUserMedia (e.g. a plain http page)', () => {
    Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: undefined });
    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    expect(result.current.status).toBe('unsupported');
  });
});

describe('classifyCameraError', () => {
  it('treats SecurityError as denied and OverconstrainedError as no camera', () => {
    expect(classifyCameraError(domError('SecurityError'))).toBe('denied');
    expect(classifyCameraError(domError('OverconstrainedError'))).toBe('no-camera');
    expect(classifyCameraError(null)).toBe('error');
  });
});
