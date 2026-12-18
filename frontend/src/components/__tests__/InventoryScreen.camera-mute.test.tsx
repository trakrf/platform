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
});

afterEach(() => {
  cleanup();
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
    fireEvent.click(screen.getAllByTitle('Mute audio')[0]);
    expect(panel).toHaveAttribute('data-muted', 'true');
    fireEvent.click(screen.getAllByTitle('Enable audio')[0]);
    expect(panel).toHaveAttribute('data-muted', 'false');
  });
});
