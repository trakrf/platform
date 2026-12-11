import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react';
import LocationsScreen from './LocationsScreen';
import { useLocationMutations } from '@/hooks/locations';

const location = { id: 7, external_key: 'LOC-001', name: 'Office' };

vi.mock('@/hooks/locations', () => ({
  useLocations: vi.fn(),
  useLocationMutations: vi.fn(),
}));
vi.mock('@/hooks/useMediaQuery', () => ({ useMediaQuery: () => true }));
vi.mock('@/stores', () => ({ useUIStore: () => ({ setActiveTab: vi.fn() }) }));
vi.mock('@/stores/locations/locationStore', () => {
  const state = {
    getLocationById: () => location,
    cache: { byId: new Map() },
    filters: {},
  };
  return { useLocationStore: (selector: (s: typeof state) => unknown) => selector(state) };
});
vi.mock('@/components/entitlement', () => ({ GatedFab: () => null }));
// Stub the location surface so the test isolates the delete confirmation.
vi.mock('@/components/locations', () => ({
  LocationStats: () => null,
  LocationSearchSort: () => null,
  LocationFormModal: () => null,
  LocationDetailsModal: () => null,
  LocationMoveModal: () => null,
  LocationMobileView: () => null,
  LocationSplitPane: ({ onDelete }: { onDelete: (id: number) => void }) => (
    <button onClick={() => onDelete(location.id)}>delete row</button>
  ),
}));

const mutations = (over: Partial<ReturnType<typeof useLocationMutations>>) =>
  vi.mocked(useLocationMutations).mockReturnValue({
    delete: vi.fn().mockResolvedValue(location.id),
    update: vi.fn(),
    isDeleting: false,
    ...over,
  } as unknown as ReturnType<typeof useLocationMutations>);

describe('LocationsScreen delete confirmation', () => {
  beforeEach(() => vi.clearAllMocks());
  afterEach(() => cleanup());

  it('deletes the chosen location on confirm', async () => {
    const del = vi.fn().mockResolvedValue(location.id);
    mutations({ delete: del });
    render(<LocationsScreen />);

    fireEvent.click(screen.getByText('delete row'));
    fireEvent.click(screen.getByTestId('modal-confirm-button'));

    await waitFor(() => expect(del).toHaveBeenCalledWith(location.id));
  });

  // A delete can take long enough to look dead. The dialog must show it is
  // working and must not take a second confirm while the first is in flight.
  it('shows progress and takes no second confirm while a delete is in flight', () => {
    const del = vi.fn();
    mutations({ delete: del, isDeleting: true });
    render(<LocationsScreen />);

    fireEvent.click(screen.getByText('delete row'));
    const confirm = screen.getByTestId('modal-confirm-button');

    expect(confirm).toHaveTextContent('Deleting…');
    expect(confirm).toBeDisabled();
    fireEvent.click(confirm);
    expect(del).not.toHaveBeenCalled();
  });
});
