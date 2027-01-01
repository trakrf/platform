import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useUIStore } from '@/stores';

vi.mock('@/hooks/assets', () => ({
  useAssets: () => ({ assets: [], isLoading: false, error: null }),
}));
vi.mock('@/hooks/locations', () => ({
  useLocations: () => ({ locations: [], isLoading: false, error: null, refetch: vi.fn() }),
}));
vi.mock('@/components/inventory/CameraPanel', () => ({
  CameraPanel: ({ muted }: { muted?: boolean }) => (
    <div data-testid="camera-panel" data-muted={String(!!muted)} />
  ),
}));

import InventoryScreen from '@/components/InventoryScreen';

const initialMode = useUIStore.getState().scanTabMode;

beforeEach(() => {
  useUIStore.setState({ scanTabMode: 'camera' });
  // From 768 px up: on a phone the camera fills the screen and has its own mute button.
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: true,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  useUIStore.setState({ scanTabMode: initialMode });
});

describe('InventoryScreen mute button in Camera mode', () => {
  it('mutes and unmutes the camera beep', () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <InventoryScreen />
      </QueryClientProvider>,
    );
    const panel = screen.getByTestId('camera-panel');
    expect(panel).toHaveAttribute('data-muted', 'false');
    // Sound lives in the toolbar's More actions menu.
    fireEvent.click(screen.getByTestId('scan-more-menu'));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Mute sound' }));
    expect(panel).toHaveAttribute('data-muted', 'true');
    fireEvent.click(screen.getByTestId('scan-more-menu'));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Turn sound on' }));
    expect(panel).toHaveAttribute('data-muted', 'false');
  });
});
