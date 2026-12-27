import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
  render as rtlRender,
  screen,
  fireEvent,
  cleanup,
  waitFor,
  type RenderOptions,
} from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactElement, ReactNode } from 'react';
import { LocationFormModal } from './LocationFormModal';
import { useLocationStore } from '@/stores/locations/locationStore';
import * as useScanToInputModule from '@/hooks/useScanToInput';
import { locationsApi } from '@/lib/api/locations';
import toast from 'react-hot-toast';
import { SENT_BEFORE_CHANGE, SESSION_CHANGED } from '@/lib/auth/tokenOrg';
import type { Location } from '@/types/locations';

vi.mock('react-hot-toast', () => ({ default: { success: vi.fn(), error: vi.fn() } }));
vi.mock('@/lib/api/locations');
vi.mock('@/lib/tags/conflictCheck', () => ({
  checkTagConflict: vi.fn().mockResolvedValue(null),
}));

// TRA-824: the modal now reads queryClient via useQueryClient to invalidate
// ['locations'] on save. Tests must mount the modal under a provider; shadow
// render() so existing call sites need no per-site changes.
const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
});
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);
const render = (ui: ReactElement, options?: Omit<RenderOptions, 'wrapper'>) =>
  rtlRender(ui, { wrapper, ...options });

describe('LocationFormModal', () => {
  afterEach(() => {
    cleanup();
  });

  const mockOnClose = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();

    // Spy on useScanToInput so the real useBarcodeStore path is bypassed
    vi.spyOn(useScanToInputModule, 'useScanToInput').mockReturnValue({
      startRfidScan: vi.fn(),
      startBarcodeScan: vi.fn(),
      stopScan: vi.fn(),
      isScanning: false,
      scanType: null,
      setFocused: vi.fn(),
    });

    // Seed real location store with spy methods so the modal's selectors resolve
    useLocationStore.setState({
      addLocation: vi.fn(),
      updateLocation: vi.fn(),
      getLocationById: vi.fn().mockReturnValue(null),
    } as any);
  });

  it('surfaces a save-time 409 detail', async () => {
    const conflictDetail =
      'tag rfid:E2-X already exists — it is attached to asset "Forklift 7" (AST-7); remove it there before attaching here';

    (locationsApi.create as any).mockRejectedValue({
      response: {
        status: 409,
        data: {
          error: {
            detail: conflictDetail,
          },
        },
      },
    });

    render(<LocationFormModal isOpen={true} mode="create" onClose={mockOnClose} />);

    // Fill in required fields
    fireEvent.change(screen.getByPlaceholderText('e.g., warehouse_a'), {
      target: { value: 'loc-test' },
    });
    fireEvent.change(screen.getByPlaceholderText('e.g., Main Warehouse'), {
      target: { value: 'Test Location' },
    });

    // Submit the form
    fireEvent.click(screen.getByText('Create Location'));

    // Expect the real detail message to appear, not the generic axios string
    await screen.findByText(/attached to asset "Forklift 7"/);
  });

  it('fires DELETE for tags removed during edit (TRA-813)', async () => {
    const locationWithTags: Location = {
      id: 7,
      external_key: 'WH-1',
      name: 'Warehouse 1',
      description: '',
      parent_id: null,
      parent_external_key: null,
      valid_from: '2024-01-01T00:00:00Z',
      valid_to: null,
      is_active: true,
      created_at: '2024-01-01T00:00:00Z',
      updated_at: '2024-01-01T00:00:00Z',
      tags: [
        { id: 101, tag_type: 'rfid', value: 'LOC-TAG-A' },
        { id: 102, tag_type: 'rfid', value: 'LOC-TAG-B' },
      ],
    };

    (locationsApi.update as any).mockResolvedValue({ data: { data: locationWithTags } });
    (locationsApi.get as any).mockResolvedValue({ data: { data: locationWithTags } });
    (locationsApi.removeTag as any).mockResolvedValue({ data: { data: { deleted: true } } });
    (locationsApi.addTag as any).mockResolvedValue({ data: { data: {} } });

    render(
      <LocationFormModal isOpen={true} mode="edit" location={locationWithTags} onClose={mockOnClose} />
    );

    const removeButtons = await screen.findAllByLabelText('Remove tag');
    expect(removeButtons.length).toBeGreaterThanOrEqual(2);

    fireEvent.click(removeButtons[0]); // remove LOC-TAG-A (id=101)

    fireEvent.click(screen.getByText('Update Location'));

    await waitFor(() => {
      expect(locationsApi.removeTag).toHaveBeenCalledWith(locationWithTags.id, 101);
    });
    expect(locationsApi.removeTag).not.toHaveBeenCalledWith(locationWithTags.id, 102);
  });

  it.each([SESSION_CHANGED, SENT_BEFORE_CHANGE])('stops when the account or organization changed halfway: %s', async (message) => {
    const tags = [
      { id: 101, tag_type: 'rfid', value: 'TAG-A' },
      { id: 102, tag_type: 'rfid', value: 'TAG-B' },
    ];
    const saved = { id: 7, external_key: 'WH-1', name: 'Warehouse 1', description: '', valid_from: '2024-01-01T00:00:00Z', valid_to: null, is_active: true, tags } as Location;
    vi.mocked(locationsApi.get).mockResolvedValue({ data: { data: saved } } as never);
    vi.mocked(locationsApi.update).mockResolvedValue({ data: { data: saved } } as never);
    vi.mocked(locationsApi.removeTag).mockRejectedValue(new Error(message));
    render(<LocationFormModal isOpen={true} mode="edit" location={saved} onClose={mockOnClose} />);

    await screen.findAllByLabelText('Remove tag');
    fireEvent.click(screen.getAllByLabelText('Remove tag')[0]);
    fireEvent.click(screen.getAllByLabelText('Remove tag')[0]);
    fireEvent.click(screen.getByText('Update Location'));

    // The update itself was saved, so not "try again". A toast, as the page may be gone.
    await screen.findByText(SENT_BEFORE_CHANGE);
    expect(toast.error).toHaveBeenCalledWith(SENT_BEFORE_CHANGE, expect.anything());
    expect(locationsApi.removeTag).toHaveBeenCalledTimes(1);
    expect(mockOnClose).not.toHaveBeenCalled();
  });

  // TRA-817: regression — re-edit on the same location after a tag removal
  // must not carry the prior open's tag-diff baseline into the next Update.
  describe('TRA-817 rapid re-edit on same location (persistent-modal lifecycle)', () => {
    const baseLocation: Location = {
      id: 7,
      external_key: 'WAREHOUSE-A',
      name: 'Warehouse A',
      description: '',
      parent_id: null,
      parent_external_key: null,
      valid_from: '2024-01-01T00:00:00Z',
      valid_to: null,
      is_active: true,
      metadata: {},
      created_at: '2024-01-01T00:00:00Z',
      updated_at: '2024-01-01T00:00:00Z',
      tags: [],
    };

    const location3Tags: Location = {
      ...baseLocation,
      tags: [
        { id: 21, tag_type: 'rfid', value: 'LOC-A' },
        { id: 22, tag_type: 'rfid', value: 'LOC-B' },
        { id: 23, tag_type: 'rfid', value: 'LOC-C' },
      ],
    };

    const location2Tags: Location = {
      ...baseLocation,
      tags: [
        { id: 21, tag_type: 'rfid', value: 'LOC-A' },
        { id: 22, tag_type: 'rfid', value: 'LOC-B' },
      ],
    };

    it('reflects the latest location prop on re-open after a prior update', async () => {
      const { rerender } = render(
        <LocationFormModal isOpen={true} mode="edit" location={location3Tags} onClose={mockOnClose} />,
      );

      await waitFor(() => {
        expect(screen.getByText('LOC-C')).toBeInTheDocument();
      });

      rerender(
        <LocationFormModal isOpen={false} mode="edit" location={location2Tags} onClose={mockOnClose} />,
      );
      rerender(
        <LocationFormModal isOpen={true} mode="edit" location={location2Tags} onClose={mockOnClose} />,
      );

      await waitFor(() => {
        expect(screen.getByText('LOC-A')).toBeInTheDocument();
        expect(screen.getByText('LOC-B')).toBeInTheDocument();
      });
      expect(screen.queryByText('LOC-C')).not.toBeInTheDocument();
    });

    it('does not fire phantom DELETEs on re-open Update with no user changes', async () => {
      (locationsApi.update as any).mockResolvedValue({ data: { data: location2Tags } });
      (locationsApi.get as any).mockResolvedValue({ data: { data: location2Tags } });
      (locationsApi.removeTag as any).mockResolvedValue({ data: {} });

      const { rerender } = render(
        <LocationFormModal isOpen={true} mode="edit" location={location3Tags} onClose={mockOnClose} />,
      );

      await waitFor(() => {
        expect(screen.getByText('LOC-C')).toBeInTheDocument();
      });

      rerender(
        <LocationFormModal isOpen={false} mode="edit" location={location2Tags} onClose={mockOnClose} />,
      );
      rerender(
        <LocationFormModal isOpen={true} mode="edit" location={location2Tags} onClose={mockOnClose} />,
      );

      await waitFor(() => {
        expect(screen.getByText('LOC-A')).toBeInTheDocument();
      });

      const submitBtn = screen.getByRole('button', { name: /Update Location/i });
      fireEvent.click(submitBtn);

      await waitFor(() => {
        expect((locationsApi.update as any)).toHaveBeenCalled();
      });

      expect((locationsApi.removeTag as any)).not.toHaveBeenCalled();
    });
  });
});
