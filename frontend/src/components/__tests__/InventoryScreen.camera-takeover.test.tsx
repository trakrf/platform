import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, act, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useUIStore } from '@/stores';

vi.mock('@/hooks/assets', () => ({
  useAssets: () => ({ assets: [], isLoading: false, error: null }),
}));
vi.mock('@/hooks/locations', () => ({
  useLocations: () => ({ locations: [], isLoading: false, error: null, refetch: vi.fn() }),
}));
const camera = vi.hoisted(() => ({ muted: undefined as boolean | undefined }));
vi.mock('@/hooks/useCameraReads', () => ({
  CAMERA_HINT: 'Hold the barcode 15–25 cm (6–10 in) from the camera.',
  useCameraReads: (opts: { muted?: boolean } = {}) => {
    camera.muted = opts.muted;
    return { videoRef: { current: null }, status: 'scanning', mirrored: false, lastRead: null, highlighted: false, failure: undefined };
  },
}));

import InventoryScreen from '@/components/InventoryScreen';

let listeners: ((e: { matches: boolean }) => void)[] = [];
/** Pretends the screen is 768 px wide or more (wide) or a phone. */
function stubWide(wide: boolean) {
  listeners = [];
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: wide,
    media: query,
    addEventListener: (_: string, fn: (e: { matches: boolean }) => void) => listeners.push(fn),
    removeEventListener: (_: string, fn: (e: { matches: boolean }) => void) => {
      listeners = listeners.filter((l) => l !== fn);
    },
  }));
}
function resizeTo(wide: boolean) {
  act(() => listeners.forEach((l) => l({ matches: wide })));
}

const show = () =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <InventoryScreen />
    </QueryClientProvider>,
  );

beforeEach(() => {
  useUIStore.setState({ scanTabMode: 'camera', scanTabModeBeforeCamera: 'rfid' });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  useUIStore.setState({ scanTabMode: 'rfid', scanTabModeBeforeCamera: 'rfid' });
});

describe('InventoryScreen camera on a phone', () => {
  it('fills the screen with the camera, in place of the page', () => {
    stubWide(false);
    show();
    const dialog = screen.getByRole('dialog', { name: 'Camera scan' });
    expect(screen.queryByRole('group', { name: 'Scan mode' })).not.toBeInTheDocument();
    expect(screen.getAllByTestId('camera-panel')).toHaveLength(1);
    expect(within(dialog).getByTestId('camera-panel')).toBeInTheDocument();
  });

  it('keeps the camera panel in the page from 768 px up', () => {
    stubWide(true);
    show();
    expect(screen.queryByRole('dialog', { name: 'Camera scan' })).not.toBeInTheDocument();
    expect(screen.getAllByTestId('camera-panel')).toHaveLength(1);
  });

  it('only takes over in Camera mode', () => {
    stubWide(false);
    useUIStore.setState({ scanTabMode: 'rfid' });
    show();
    expect(screen.queryByRole('dialog', { name: 'Camera scan' })).not.toBeInTheDocument();
  });

  it('mutes the beep from the top bar', () => {
    stubWide(false);
    show();
    expect(camera.muted).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'Mute sound' }));
    expect(camera.muted).toBe(true);
  });

  it('turning the phone across 768 px shows one camera at a time', () => {
    stubWide(false);
    show();
    resizeTo(true);
    expect(screen.queryByRole('dialog', { name: 'Camera scan' })).not.toBeInTheDocument();
    expect(screen.getAllByTestId('camera-panel')).toHaveLength(1);
    resizeTo(false);
    expect(screen.getByRole('dialog', { name: 'Camera scan' })).toBeInTheDocument();
    expect(screen.getAllByTestId('camera-panel')).toHaveLength(1);
  });

  it('leaving puts focus on the mode it went back to', () => {
    stubWide(false);
    show();
    fireEvent.click(screen.getByRole('button', { name: 'Leave camera' }));
    expect(screen.queryByRole('dialog', { name: 'Camera scan' })).not.toBeInTheDocument();
    const rfid = screen.getByRole('button', { name: 'RFID' });
    expect(rfid).toHaveAttribute('aria-pressed', 'true');
    expect(rfid).toHaveFocus();
  });
});
