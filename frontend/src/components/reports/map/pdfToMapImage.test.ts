import { describe, it, expect, vi } from 'vitest';
import { isPdf, PdfTooLargeError, rasterizeToFit, RASTER_LONG_EDGES, scaleForLongEdge, shrinkImage } from './pdfToMapImage';

const blobOf = (bytes: number, type = 'image/webp') => new Blob([new Uint8Array(bytes)], { type });

describe('isPdf', () => {
  it('recognises a PDF by type or by extension', () => {
    expect(isPdf(new File(['x'], 'plan.bin', { type: 'application/pdf' }))).toBe(true);
    expect(isPdf(new File(['x'], 'Plan.PDF', { type: '' }))).toBe(true);
    expect(isPdf(new File(['x'], 'plan.png', { type: 'image/png' }))).toBe(false);
  });
});

describe('scaleForLongEdge', () => {
  it('scales the longer side to the target, landscape or portrait', () => {
    expect(scaleForLongEdge(1000, 500, 3000)).toBe(3);
    expect(scaleForLongEdge(612, 792, 1584)).toBe(2);
  });
});

describe('shrinkImage', () => {
  it('passes an image already under the limit through untouched', async () => {
    const file = new File(['\x89PNG'], 'plan.png', { type: 'image/png' });
    await expect(shrinkImage(file, 1000)).resolves.toBe(file);
  });
});

describe('rasterizeToFit', () => {
  it('returns the first size that fits, named after the page and encoding', async () => {
    const render = vi.fn(async () => blobOf(100));
    const file = await rasterizeToFit(render, 2, 1000, 'plan');
    expect(render).toHaveBeenCalledTimes(1);
    expect(render).toHaveBeenCalledWith(2, RASTER_LONG_EDGES[0]);
    expect(file.name).toBe('plan-page2.webp');
    expect(file.type).toBe('image/webp');
  });

  it('steps down the size until the image is under the limit', async () => {
    const render = vi.fn(async (_page: number, edge: number) => blobOf(edge === RASTER_LONG_EDGES[2] ? 900 : 5000, 'image/jpeg'));
    const file = await rasterizeToFit(render, 1, 1000, 'plan');
    expect(render.mock.calls.map((c) => c[1])).toEqual(RASTER_LONG_EDGES);
    expect(file.name).toBe('plan-page1.jpg');
    expect(file.size).toBe(900);
  });

  it('gives up with a clear error when no size fits', async () => {
    await expect(rasterizeToFit(async () => blobOf(5000), 1, 1000, 'plan')).rejects.toBeInstanceOf(PdfTooLargeError);
  });
});
