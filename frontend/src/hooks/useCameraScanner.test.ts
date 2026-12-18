import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook, waitFor, act } from '@testing-library/react';
import type { RefObject } from 'react';

const detect = vi.fn();
const detectorCtor = vi.fn();
const captureException = vi.fn();

vi.mock('@sentry/react', () => ({
  captureException: (...args: unknown[]) => captureException(...args),
}));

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

import {
  useCameraScanner,
  classifyCameraError,
  MAX_DECODE_FAILURES,
} from './useCameraScanner';
import { loadBarcodeDetector } from '@/lib/camera/zxing';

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
  captureException.mockReset();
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
      formats: expect.arrayContaining([
        'code_128',
        'qr_code',
        'data_matrix',
        'ean_13',
        'code_39',
        'itf',
      ]),
    });
  });

  it('mirrors a front-facing camera', async () => {
    getUserMedia.mockResolvedValue(fakeStream('user').stream);
    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe('scanning'));
    expect(result.current.mirrored).toBe(true);
  });

  it('does not mirror a camera that reports no facing mode', async () => {
    getUserMedia.mockResolvedValue(fakeStream(undefined).stream);
    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe('scanning'));
    expect(result.current.mirrored).toBe(false);
  });

  it.each([
    ['code_39', 'Code 39'],
    ['itf', 'Interleaved 2 of 5'],
  ])('reports %s with the sled name %s', async (format, symbology) => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect.mockResolvedValueOnce([{ rawValue: 'ASSET-7', format }]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(onRead).toHaveBeenCalledWith({ barcode: 'ASSET-7', symbology }));
  });

  it('keeps scanning when the read handler throws, and delivers the rest of the frame', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    let n = 0;
    // A new pair of labels every frame, so every frame calls the handler.
    detect.mockImplementation(async () => {
      n += 1;
      return [
        { rawValue: `BAD-${n}`, format: 'code_128' },
        { rawValue: `OK-${n}`, format: 'code_128' },
      ];
    });
    const onRead = vi.fn((read: { barcode: string }) => {
      if (read.barcode.startsWith('BAD')) throw new Error('handler bug');
    });
    const errors = vi.spyOn(console, 'error').mockImplementation(() => {});

    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(detect.mock.calls.length).toBeGreaterThan(MAX_DECODE_FAILURES), {
      timeout: 3000,
    });
    expect(result.current.status).toBe('scanning');
    expect(onRead).toHaveBeenCalledWith({ barcode: 'OK-1', symbology: 'Code 128' });
    expect(errors).toHaveBeenCalledWith('[camera] read handler failed', expect.any(Error));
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

  it('strips a numeric read the way the sled does, and leaves one with letters alone', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect.mockResolvedValueOnce([
      { rawValue: '0024600017077', format: 'ean_13' },
      { rawValue: '0012-AB', format: 'code_128' },
    ]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(onRead).toHaveBeenCalledTimes(2));
    expect(onRead).toHaveBeenCalledWith({ barcode: '24600017077', symbology: 'EAN/UPC' });
    expect(onRead).toHaveBeenCalledWith({ barcode: '0012-AB', symbology: 'Code 128' });
  });

  it('reports a label held in view once', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect.mockResolvedValue([{ rawValue: 'QR-1', format: 'qr_code' }]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(detect.mock.calls.length).toBeGreaterThanOrEqual(4));
    expect(onRead).toHaveBeenCalledTimes(1);
    expect(onRead).toHaveBeenCalledWith({ barcode: 'QR-1', symbology: 'QR Code' });
  });

  it('reports a different label at once', async () => {
    getUserMedia.mockResolvedValue(fakeStream('environment').stream);
    detect
      .mockResolvedValueOnce([{ rawValue: 'A', format: 'code_128' }])
      .mockResolvedValueOnce([{ rawValue: 'A', format: 'code_128' }])
      .mockResolvedValueOnce([{ rawValue: 'B', format: 'code_128' }]);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));

    await waitFor(() => expect(onRead).toHaveBeenCalledTimes(2));
    expect(onRead).toHaveBeenNthCalledWith(1, { barcode: 'A', symbology: 'Code 128' });
    expect(onRead).toHaveBeenNthCalledWith(2, { barcode: 'B', symbology: 'Code 128' });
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
      expect(onRead).toHaveBeenCalledWith({ barcode: '123456789012', symbology: 'EAN/UPC' }),
    );
  });

  it('gives up and turns the camera off when every frame fails to decode', async () => {
    const { stream, track } = fakeStream('environment');
    getUserMedia.mockResolvedValue(stream);
    detect.mockRejectedValue(new Error('wasm not loaded'));
    const ref = fakeVideo();

    const { result } = renderHook(() => useCameraScanner(ref, vi.fn()));

    const errors = vi.spyOn(console, 'error').mockImplementation(() => {});

    await waitFor(() => expect(result.current.status).toBe('scan-error'), { timeout: 3000 });
    expect(detect).toHaveBeenCalledTimes(MAX_DECODE_FAILURES);
    expect(track.stop).toHaveBeenCalled();
    expect(ref.current!.srcObject).toBeNull();
    expect(errors).toHaveBeenCalledWith('[camera] scan-error', expect.any(Error));
    expect(captureException).toHaveBeenCalledWith(expect.any(Error), {
      tags: { feature: 'camera-scan', status: 'scan-error' },
    });
  });

  it('reports a decoder that fails to load and turns the camera off', async () => {
    const { stream, track } = fakeStream('environment');
    getUserMedia.mockResolvedValue(stream);
    vi.mocked(loadBarcodeDetector).mockRejectedValueOnce(new Error('wasm 404'));
    vi.spyOn(console, 'error').mockImplementation(() => {});

    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));

    await waitFor(() => expect(result.current.status).toBe('scan-error'));
    expect(track.stop).toHaveBeenCalled();
    expect(captureException).toHaveBeenCalledTimes(1);
  });

  it('reports a playback failure without blaming another app', async () => {
    const { stream, track } = fakeStream('environment');
    getUserMedia.mockResolvedValue(stream);
    const ref = fakeVideo();
    vi.mocked(ref.current!.play).mockRejectedValueOnce(domError('NotAllowedError'));

    const { result } = renderHook(() => useCameraScanner(ref, vi.fn()));

    await waitFor(() => expect(result.current.status).toBe('scan-error'));
    expect(track.stop).toHaveBeenCalled();
  });

  it('does not report a playback abort caused by leaving Camera mode', async () => {
    const { stream, track } = fakeStream('environment');
    getUserMedia.mockResolvedValue(stream);
    const ref = fakeVideo();
    let abort!: () => void;
    vi.mocked(ref.current!.play).mockReturnValueOnce(
      new Promise<void>((_, reject) => (abort = () => reject(domError('AbortError')))),
    );
    const errors = vi.spyOn(console, 'error');

    const { result, unmount } = renderHook(() => useCameraScanner(ref, vi.fn()));
    await waitFor(() => expect(ref.current!.play).toHaveBeenCalled());
    const before = result.current.status;
    unmount();
    await act(async () => abort());

    expect(before).toBe('starting');
    expect(track.stop).toHaveBeenCalled();
    expect(errors).not.toHaveBeenCalled();
  });

  it('does not open the camera without a video element', async () => {
    const { result } = renderHook(() =>
      useCameraScanner({ current: null } as RefObject<HTMLVideoElement>, vi.fn()),
    );

    await waitFor(() => expect(result.current.status).toBe('scan-error'));
    expect(getUserMedia).not.toHaveBeenCalled();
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

  it('does not read a label again after a tab switch', async () => {
    const first = fakeStream('environment');
    const second = fakeStream('environment');
    getUserMedia.mockResolvedValueOnce(first.stream).mockResolvedValueOnce(second.stream);
    detect.mockResolvedValue([{ rawValue: 'STILL-THERE', format: 'code_128' }]);
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    const onRead = vi.fn();

    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, onRead));
    await waitFor(() => expect(onRead).toHaveBeenCalledTimes(1));

    hidden = true;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    hidden = false;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await waitFor(() => expect(result.current.status).toBe('scanning'));
    const before = detect.mock.calls.length;
    await waitFor(() => expect(detect.mock.calls.length).toBeGreaterThanOrEqual(before + 3));

    expect(getUserMedia).toHaveBeenCalledTimes(2);
    expect(onRead).toHaveBeenCalledTimes(1);
  });

  it('does not read a label again after the tab was hidden longer than the repeat window', async () => {
    getUserMedia.mockImplementation(async () => fakeStream('environment').stream);
    detect.mockResolvedValue([{ rawValue: 'STILL-THERE', format: 'code_128' }]);
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    let skipped = 0;
    const realNow = Date.now;
    vi.spyOn(Date, 'now').mockImplementation(() => realNow() + skipped);
    const onRead = vi.fn();

    const video = fakeVideo();
    renderHook(() => useCameraScanner(video, onRead));
    await waitFor(() => expect(onRead).toHaveBeenCalledTimes(1));

    hidden = true;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    skipped = 60_000;
    hidden = false;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    const before = detect.mock.calls.length;
    await waitFor(() => expect(detect.mock.calls.length).toBeGreaterThanOrEqual(before + 3));

    expect(getUserMedia).toHaveBeenCalledTimes(2);
    expect(onRead).toHaveBeenCalledTimes(1);
  });

  it('stays off after a failure when the tab is shown again', async () => {
    getUserMedia.mockRejectedValue(domError('NotAllowedError'));
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);

    const video = fakeVideo();
    const { result } = renderHook(() => useCameraScanner(video, vi.fn()));
    await waitFor(() => expect(result.current.status).toBe('denied'));

    hidden = true;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    hidden = false;
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });

    expect(result.current.status).toBe('denied');
    expect(getUserMedia).toHaveBeenCalledTimes(1);
    // Denied is the user's choice, not a fault: nothing goes to Sentry.
    expect(captureException).not.toHaveBeenCalled();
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
