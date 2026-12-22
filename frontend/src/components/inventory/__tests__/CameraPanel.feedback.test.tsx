import '@testing-library/jest-dom';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, cleanup, act } from '@testing-library/react';
import { FakeAudioContext } from '@/lib/camera/testAudioContext';

// The real camera hook and repeat filter, over a fake camera and decoder.
const detect = vi.hoisted(() => vi.fn());
const route = vi.hoisted(() => vi.fn());

vi.mock('@/lib/camera/zxing', () => ({
  loadBarcodeDetector: async () => ({
    BarcodeDetector: class {
      detect = detect;
    },
  }),
}));
vi.mock('@/lib/device/barcode-bridge', () => ({ routeBarcodeRead: route }));

import { CameraPanel } from '../CameraPanel';

const inView = (...values: string[]) =>
  detect.mockResolvedValue(values.map((rawValue) => ({ rawValue, format: 'code_128' })));

const wait = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

const highlight = () => screen.queryByTestId('camera-read-highlight');

beforeEach(() => {
  vi.useFakeTimers();
  FakeAudioContext.reset();
  vi.stubGlobal('AudioContext', FakeAudioContext);
  detect.mockReset().mockResolvedValue([]);
  route.mockReset();
  const track = { stop: vi.fn(), getSettings: () => ({ facingMode: 'environment' }) };
  Object.defineProperty(navigator, 'mediaDevices', {
    configurable: true,
    value: {
      getUserMedia: async () => ({ getTracks: () => [track], getVideoTracks: () => [track] }),
    },
  });
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined);
  vi.spyOn(HTMLMediaElement.prototype, 'readyState', 'get').mockReturnValue(4);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: undefined });
});

describe('CameraPanel read feedback', () => {
  it('gives one read and one beep for a label held in view for 5 s', async () => {
    render(<CameraPanel />);
    inView('LABEL-1');
    await wait(5000);
    expect(detect.mock.calls.length).toBeGreaterThan(10);
    expect(route).toHaveBeenCalledTimes(1);
    expect(FakeAudioContext.beeps).toBe(1);
  });

  it('gives two reads and two beeps for two labels in a row', async () => {
    render(<CameraPanel />);
    inView('LABEL-1');
    await wait(500);
    inView('LABEL-2');
    await wait(500);
    expect(route.mock.calls.map(([read]) => read.barcode)).toEqual(['LABEL-1', 'LABEL-2']);
    expect(FakeAudioContext.beeps).toBe(2);
  });

  it('highlights the viewfinder briefly on a read', async () => {
    render(<CameraPanel />);
    await wait(500);
    expect(highlight()).not.toBeInTheDocument();
    inView('LABEL-1');
    await wait(150);
    expect(highlight()).toBeInTheDocument();
    await wait(1000);
    expect(highlight()).not.toBeInTheDocument();
  });

  it('shows the last value read in place of the distance hint', async () => {
    render(<CameraPanel />);
    const panel = screen.getByTestId('camera-panel');
    expect(panel).toHaveTextContent(/15–25 cm/);
    inView('LABEL-1');
    await wait(500);
    expect(screen.getByRole('status')).toHaveTextContent('LABEL-1');
    expect(panel).not.toHaveTextContent(/15–25 cm/);
    inView('LABEL-2');
    await wait(500);
    expect(screen.getByRole('status')).toHaveTextContent('LABEL-2');
  });

  it('keeps the highlight and the value, without the beep, when muted', async () => {
    render(<CameraPanel muted />);
    inView('LABEL-1');
    await wait(200);
    expect(FakeAudioContext.beeps).toBe(0);
    expect(highlight()).toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveTextContent('LABEL-1');
  });

  it('follows the mute button without restarting the camera', async () => {
    const { rerender } = render(<CameraPanel muted />);
    inView('LABEL-1');
    await wait(500);
    rerender(<CameraPanel muted={false} />);
    inView('LABEL-2');
    await wait(500);
    expect(FakeAudioContext.beeps).toBe(1);
    expect(route).toHaveBeenCalledTimes(2);
  });

  it('gives no feedback for a read that was not recorded', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    route.mockImplementation(() => {
      throw new Error('store failed');
    });
    render(<CameraPanel />);
    inView('LABEL-1');
    await wait(500);
    expect(route).toHaveBeenCalled();
    expect(FakeAudioContext.beeps).toBe(0);
    expect(highlight()).not.toBeInTheDocument();
  });

  it('gives no feedback for a read the form refuses', async () => {
    const onRead = vi.fn(() => false);
    render(<CameraPanel onRead={onRead} />);
    inView('SAME-1');
    await wait(500);
    expect(onRead).toHaveBeenCalledTimes(1);
    expect(FakeAudioContext.beeps).toBe(0);
    expect(highlight()).not.toBeInTheDocument();
    expect(screen.getByRole('status')).not.toHaveTextContent('SAME-1');
  });

  it('gives feedback for a read the form takes', async () => {
    const onRead = vi.fn(() => true);
    render(<CameraPanel onRead={onRead} />);
    inView('NEW-1');
    await wait(150);
    expect(FakeAudioContext.beeps).toBe(1);
    expect(highlight()).toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveTextContent('NEW-1');
  });

  it('closes the sound when Camera mode is left', async () => {
    const { unmount } = render(<CameraPanel />);
    inView('LABEL-1');
    await wait(500);
    unmount();
    expect(FakeAudioContext.instances.every((ctx) => ctx.state === 'closed')).toBe(true);
  });
});
