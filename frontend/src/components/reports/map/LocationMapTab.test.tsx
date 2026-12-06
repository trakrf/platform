import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent, act } from '@testing-library/react';
import type { LiveRecord } from '@/types/locationMaps';
import type { MapStreamFrame } from '@/lib/api/locationMaps';

const api = vi.hoisted(() => ({
  list: vi.fn(),
  get: vi.fn(),
  getImageBlob: vi.fn(),
  putImage: vi.fn(),
  putPins: vi.fn(),
  remove: vi.fn(),
}));

/** The open map stream: the test pushes frames through it. */
const stream = vi.hoisted(() => ({
  open: vi.fn(),
  onFrames: null as null | ((f: MapStreamFrame[]) => void),
  close: vi.fn(),
}));

vi.mock('@/lib/api/locationMaps', async (orig) => ({
  ...(await orig<typeof import('@/lib/api/locationMaps')>()),
  locationMapsApi: api,
  openLocationMapStream: stream.open,
}));

const role = vi.hoisted(() => ({ current: 'viewer' as string, org: 1 }));
vi.mock('@/stores', () => ({
  useOrgStore: (sel: (s: { currentRole: string; currentOrg: { id: number } }) => unknown) =>
    sel({ currentRole: role.current, currentOrg: { id: role.org } }),
}));

vi.mock('@/hooks/locations/useLocations', () => ({
  useLocations: () => ({
    locations: [
      { id: 1, name: 'Warehouse', parent_id: null, external_key: 'WH' },
      { id: 3, name: 'Office', parent_id: 1, external_key: 'OFF' },
      { id: 4, name: 'Dock', parent_id: 1, external_key: 'DOCK' },
    ],
  }),
}));

const rec = (asset_id: number, name: string, is_person: boolean, over: Partial<LiveRecord> = {}): LiveRecord => ({
  kind: 'position',
  asset_id,
  observed_at: new Date().toISOString(),
  source: 'rssi_arbiter',
  location_id: 3,
  confidence: 1,
  stored_location_id: 3,
  name,
  external_key: `K${asset_id}`,
  is_person,
  ...over,
});

const snapshot: MapStreamFrame = {
  type: 'snapshot',
  records: [rec(10, 'Alice', true), rec(11, 'Laptop cart', false)],
};

/** Push frames down the open stream. */
const push = (...frames: MapStreamFrame[]) => act(() => stream.onFrames!(frames));

const pdf = vi.hoisted(() => ({ openPdf: vi.fn(), shrinkImage: vi.fn() }));
vi.mock('./pdfToMapImage', async (orig) => ({
  ...(await orig<typeof import('./pdfToMapImage')>()),
  openPdf: pdf.openPdf,
  shrinkImage: pdf.shrinkImage,
}));

import { LocationMapTab } from './LocationMapTab';

/** A stand-in pdf.js document whose pages render to a small WebP. */
function fakePdf(pageCount: number) {
  return {
    pageCount,
    render: vi.fn(async () => new Blob([new Uint8Array(10)], { type: 'image/webp' })),
    destroy: vi.fn(),
  };
}

/** Admin on an existing map with no image yet, ready to pick a file. */
async function adminOnEmptyMap() {
  role.current = 'admin';
  api.list.mockResolvedValue({ data: { data: [] } });
  api.putImage.mockResolvedValue({
    data: { data: { location_id: 1, location_name: 'Warehouse', content_type: 'image/webp', byte_size: 10, sha256: 'x', updated_at: '', pins: [] } },
  });
  render(<LocationMapTab />);
  fireEvent.change(await screen.findByTestId('location-map-new-empty'), { target: { value: '1' } });
}

const pickFile = (file: File) => fireEvent.change(screen.getByTestId('location-map-file'), { target: { files: [file] } });
const pdfFile = () => new File(['%PDF-1.7'], 'Floor 2.pdf', { type: 'application/pdf' });

beforeEach(() => {
  vi.clearAllMocks();
  pdf.shrinkImage.mockImplementation(async (f: File) => f);
  role.current = 'viewer';
  role.org = 1;
  globalThis.URL.createObjectURL = vi.fn(() => 'blob:map');
  globalThis.URL.revokeObjectURL = vi.fn();
  api.list.mockResolvedValue({ data: { data: [{ location_id: 1, location_name: 'Warehouse', pin_count: 2, updated_at: '' }] } });
  api.get.mockResolvedValue({
    data: {
      data: {
        location_id: 1, location_name: 'Warehouse', content_type: 'image/png', byte_size: 10, sha256: 'abc', updated_at: '',
        pins: [{ location_id: 3, x_pct: 20, y_pct: 30 }, { location_id: 4, x_pct: 70, y_pct: 60 }],
      },
    },
  });
  api.getImageBlob.mockResolvedValue({ data: new Blob(['x'], { type: 'image/png' }) });
  stream.onFrames = null;
  stream.open.mockImplementation((opts: { onFrames: (f: MapStreamFrame[]) => void }) => {
    stream.onFrames = opts.onFrames;
    return { close: stream.close };
  });
});

/** Render, wait for the stream to open, and send it the snapshot. */
async function renderLive() {
  render(<LocationMapTab />);
  await waitFor(() => expect(stream.onFrames).not.toBeNull());
  push(snapshot);
}

describe('LocationMapTab', () => {
  it('opens the first map and draws live counts at each pinned zone', async () => {
    await renderLive();
    expect(stream.open).toHaveBeenCalledWith(expect.objectContaining({ locationId: 1 }));
    await waitFor(() => expect(screen.getByTestId('location-map-pin-3-people').textContent).toBe('1'));
    expect(screen.getByTestId('location-map-pin-3-assets').textContent).toBe('1');
    expect(screen.getByTestId('location-map-pin-4-people').textContent).toBe('0');
    expect(screen.getByTestId('location-map-occupant-10').textContent).toContain('Alice');
    expect(screen.getByTestId('location-map-occupant-10').textContent).toContain('live');
    expect(screen.queryByTestId('location-map-edit')).toBeNull();
  });

  it('moves an asset when a record arrives, and shades both rooms while uncertain', async () => {
    await renderLive();
    push({ type: 'record', record: rec(10, 'Alice', true, { location_id: 4, alternate_location_id: 3, confidence: 0.3 }) });
    expect(screen.getByTestId('location-map-pin-4-people').textContent).toBe('1');
    expect(screen.getByTestId('location-map-pin-3-people').textContent).toBe('0');
    expect(screen.getByTitle(/^Dock:.*uncertain/)).toBeTruthy();
    expect(screen.getByTitle(/^Office:.*uncertain/)).toBeTruthy();
    push({ type: 'record', record: rec(10, 'Alice', true, { location_id: 4 }) });
    expect(screen.queryByTitle(/uncertain/)).toBeNull();
  });

  it('fades a not-heard asset, then removes it', async () => {
    await renderLive();
    vi.useFakeTimers();
    try {
      push({ type: 'record', record: rec(11, 'Laptop cart', false, { kind: 'not_heard' }) });
      expect(screen.getByTestId('location-map-occupant-11').dataset.fading).toBe('true');
      act(() => vi.advanceTimersByTime(1000));
      expect(screen.queryByTestId('location-map-occupant-11')).toBeNull();
      expect(screen.getByTestId('location-map-pin-3-assets').textContent).toBe('0');
    } finally {
      vi.useRealTimers();
    }
  });

  it('closes the stream while editing pins and reopens it after', async () => {
    role.current = 'admin';
    await renderLive();
    fireEvent.click(screen.getByTestId('location-map-edit'));
    expect(stream.close).toHaveBeenCalled();
    expect(stream.open).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByText('Cancel'));
    await waitFor(() => expect(stream.open).toHaveBeenCalledTimes(2));
  });

  it("drops the previous org's map and opens the new org's on an org switch", async () => {
    const { rerender } = render(<LocationMapTab />);
    await waitFor(() => expect(stream.onFrames).not.toBeNull());
    push(snapshot);
    await waitFor(() => expect(screen.getByTestId('location-map-occupant-10')).toBeTruthy());

    api.list.mockResolvedValue({ data: { data: [{ location_id: 4, location_name: 'Dock', pin_count: 0, updated_at: '' }] } });
    api.get.mockResolvedValue({
      data: { data: { location_id: 4, location_name: 'Dock', content_type: 'image/png', byte_size: 10, sha256: 'def', updated_at: '', pins: [] } },
    });
    role.org = 2;
    rerender(<LocationMapTab />);

    expect(stream.close).toHaveBeenCalled();
    expect(screen.queryByTestId('location-map-occupant-10')).toBeNull();
    await waitFor(() => expect(stream.open).toHaveBeenLastCalledWith(expect.objectContaining({ locationId: 4 })));
    expect(api.list).toHaveBeenCalledTimes(2);
  });

  it('filters to people only', async () => {
    await renderLive();
    await waitFor(() => screen.getByTestId('location-map-occupant-11'));
    fireEvent.change(screen.getByLabelText('Show'), { target: { value: 'people' } });
    expect(screen.queryByTestId('location-map-occupant-11')).toBeNull();
    expect(screen.getByTestId('location-map-pin-3-assets').textContent).toBe('0');
  });

  it('lets an admin place a pin and save', async () => {
    role.current = 'admin';
    api.putPins.mockResolvedValue({ data: { data: { location_id: 1, pins: [] } } });
    render(<LocationMapTab />);
    fireEvent.click(await screen.findByTestId('location-map-edit'));
    fireEvent.change(screen.getByTestId('location-map-place-select'), { target: { value: '4' } });
    const img = screen.getByTestId('location-map-image');
    img.getBoundingClientRect = () => ({ left: 0, top: 0, width: 200, height: 100 }) as DOMRect;
    fireEvent.click(img, { clientX: 50, clientY: 50 });
    fireEvent.click(screen.getByTestId('location-map-save'));
    await waitFor(() =>
      expect(api.putPins).toHaveBeenCalledWith(1, [
        { location_id: 3, x_pct: 20, y_pct: 30 },
        { location_id: 4, x_pct: 25, y_pct: 50 },
      ]),
    );
  });

  it('with no maps yet, lets an admin pick a location and upload from the empty state', async () => {
    role.current = 'admin';
    api.list.mockResolvedValue({ data: { data: [] } });
    api.putImage.mockResolvedValue({
      data: { data: { location_id: 1, location_name: 'Warehouse', content_type: 'image/png', byte_size: 1, sha256: 'x', updated_at: '', pins: [] } },
    });
    render(<LocationMapTab />);
    fireEvent.change(await screen.findByTestId('location-map-new-empty'), { target: { value: '1' } });
    expect(screen.getByTestId('location-map-upload-empty')).toBeTruthy();
    const file = new File(['\x89PNG'], 'plan.png', { type: 'image/png' });
    fireEvent.change(screen.getByTestId('location-map-file'), { target: { files: [file] } });
    await waitFor(() => expect(api.putImage).toHaveBeenCalledWith(1, file));
  });

  it('shows a viewer no upload controls', async () => {
    api.list.mockResolvedValue({ data: { data: [] } });
    render(<LocationMapTab />);
    await screen.findByText('No maps have been set up for this organization.');
    expect(screen.queryByTestId('location-map-new-empty')).toBeNull();
    expect(screen.queryByTestId('location-map-file')).toBeNull();
  });

  describe('after an upload', () => {
    it('a first upload opens Edit pins, ready to place the first child', async () => {
      await adminOnEmptyMap();
      pickFile(new File(['\x89PNG'], 'plan.png', { type: 'image/png' }));
      const place = (await screen.findByTestId('location-map-place-select')) as HTMLSelectElement;
      expect(place.value).toBe('3');
      expect(screen.getByTestId('location-map-save')).toBeTruthy();
    });

    it('replacing an image opens Edit pins with the existing pins kept', async () => {
      role.current = 'admin';
      api.putImage.mockImplementation(async () => api.get());
      api.putPins.mockResolvedValue({ data: { data: { location_id: 1, pins: [] } } });
      render(<LocationMapTab />);
      await screen.findByTestId('location-map-edit');
      pickFile(new File(['\x89PNG'], 'plan2.png', { type: 'image/png' }));
      fireEvent.click(await screen.findByTestId('location-map-save'));
      await waitFor(() =>
        expect(api.putPins).toHaveBeenCalledWith(1, [
          { location_id: 3, x_pct: 20, y_pct: 30 },
          { location_id: 4, x_pct: 70, y_pct: 60 },
        ]),
      );
    });
  });

  describe('pasting a screenshot', () => {
    const paste = (files: File[]) => fireEvent.paste(window, { clipboardData: { files } });
    const shot = () => new File(['\x89PNG'], 'image.png', { type: 'image/png' });

    it('uploads a pasted image on a map with no image yet', async () => {
      await adminOnEmptyMap();
      paste([shot()]);
      await waitFor(() => expect(api.putImage).toHaveBeenCalledTimes(1));
      expect((api.putImage.mock.calls[0][1] as File).type).toBe('image/png');
    });

    it('asks before a paste replaces an existing image', async () => {
      role.current = 'admin';
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false);
      render(<LocationMapTab />);
      await screen.findByTestId('location-map-edit');
      paste([shot()]);
      expect(confirm).toHaveBeenCalled();
      expect(api.putImage).not.toHaveBeenCalled();
      confirm.mockRestore();
    });

    it('ignores a paste from a viewer', async () => {
      render(<LocationMapTab />);
      await screen.findByTestId('location-map-pin-3-people');
      paste([shot()]);
      expect(api.putImage).not.toHaveBeenCalled();
    });

    it('ignores a paste with no image in it', async () => {
      await adminOnEmptyMap();
      paste([new File(['hello'], 'note.txt', { type: 'text/plain' })]);
      expect(api.putImage).not.toHaveBeenCalled();
    });

    it('ignores a paste into the search box', async () => {
      role.current = 'admin';
      render(<LocationMapTab />);
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true);
      const search = await screen.findByTestId('location-map-search');
      fireEvent.paste(search, { clipboardData: { files: [shot()] } });
      expect(confirm).not.toHaveBeenCalled();
      expect(api.putImage).not.toHaveBeenCalled();
      confirm.mockRestore();
    });
  });

  describe('large images', () => {
    it('shrinks an image over 5 MB before uploading it', async () => {
      const small = new File(['x'], 'big.webp', { type: 'image/webp' });
      pdf.shrinkImage.mockResolvedValue(small);
      await adminOnEmptyMap();
      const big = new File(['\x89PNG'], 'big.png', { type: 'image/png' });
      Object.defineProperty(big, 'size', { value: 8 * 1024 * 1024 });
      pickFile(big);
      await waitFor(() => expect(api.putImage).toHaveBeenCalledWith(1, small));
      expect(pdf.shrinkImage).toHaveBeenCalledWith(big, 5 * 1024 * 1024);
    });
  });

  describe('PDF floor plans', () => {
    it('offers PDF in the file picker', async () => {
      await adminOnEmptyMap();
      expect(screen.getByTestId('location-map-file').getAttribute('accept')).toContain('application/pdf');
    });

    it('converts a one-page PDF and uploads the image, not the PDF', async () => {
      const doc = fakePdf(1);
      pdf.openPdf.mockResolvedValue(doc);
      await adminOnEmptyMap();
      pickFile(pdfFile());
      await waitFor(() => expect(api.putImage).toHaveBeenCalledTimes(1));
      const uploaded = api.putImage.mock.calls[0][1] as File;
      expect(uploaded.type).toBe('image/webp');
      expect(uploaded.name).toBe('Floor 2-page1.webp');
      expect(doc.render).toHaveBeenCalledWith(1, 3000);
      expect(doc.destroy).toHaveBeenCalled();
    });

    it('asks which page of a multi-page PDF to use', async () => {
      const doc = fakePdf(3);
      pdf.openPdf.mockResolvedValue(doc);
      await adminOnEmptyMap();
      pickFile(pdfFile());
      fireEvent.change(await screen.findByTestId('location-map-pdf-page'), { target: { value: '2' } });
      expect(api.putImage).not.toHaveBeenCalled();
      fireEvent.click(screen.getByTestId('location-map-pdf-use'));
      await waitFor(() => expect(api.putImage).toHaveBeenCalledTimes(1));
      expect(doc.render).toHaveBeenCalledWith(2, 3000);
      await waitFor(() => expect(screen.queryByTestId('location-map-pdf-page')).toBeNull());
      expect(doc.destroy).toHaveBeenCalled();
    });

    it('cancelling the page choice uploads nothing and frees the PDF', async () => {
      const doc = fakePdf(2);
      pdf.openPdf.mockResolvedValue(doc);
      await adminOnEmptyMap();
      pickFile(pdfFile());
      fireEvent.click(await screen.findByTestId('location-map-pdf-cancel'));
      expect(screen.queryByTestId('location-map-pdf-page')).toBeNull();
      expect(doc.destroy).toHaveBeenCalled();
      expect(api.putImage).not.toHaveBeenCalled();
    });

    it('refuses a PDF over 50 MB without opening it', async () => {
      await adminOnEmptyMap();
      const big = pdfFile();
      Object.defineProperty(big, 'size', { value: 51 * 1024 * 1024 });
      pickFile(big);
      expect(pdf.openPdf).not.toHaveBeenCalled();
      expect(api.putImage).not.toHaveBeenCalled();
    });
  });
});
