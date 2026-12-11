/**
 * Turn one page of a PDF floor plan into a map image, in the browser.
 *
 * The backend stores and serves only raster images (PNG, JPEG, WebP) and
 * never parses a PDF. A PDF is rasterised here instead, and the result is
 * uploaded like any other image. Pins are percentages of the image, so a map
 * that began as a PDF behaves exactly like one that began as a PNG.
 *
 * pdf.js is loaded only when a PDF is chosen, so the Reports page does not
 * carry it. The legacy build is used for its polyfills: the modern build
 * relies on JavaScript features older browsers lack.
 */

export const PDF_TYPE = 'application/pdf';

/**
 * Long-edge sizes tried in order until the image fits under the upload limit.
 * 3000 px keeps room labels on a dense floor plan readable.
 */
export const RASTER_LONG_EDGES = [3000, 2000, 1400];

const QUALITY = 0.85;

export function isPdf(file: File): boolean {
  return file.type === PDF_TYPE || /\.pdf$/i.test(file.name);
}

/** The render scale that makes a page's longer side `longEdge` pixels. */
export function scaleForLongEdge(width: number, height: number, longEdge: number): number {
  return longEdge / Math.max(width, height);
}

/** Renders one page at a long-edge size and returns the encoded image. */
export type RenderPage = (page: number, longEdge: number) => Promise<Blob>;

export class PdfTooLargeError extends Error {
  constructor() {
    super('This image is too detailed to fit in 5 MB, even at a reduced size.');
    this.name = 'PdfTooLargeError';
  }
}

/**
 * Render `page` at each size in RASTER_LONG_EDGES until the image is at most
 * `maxBytes`, and return it as a File ready to upload.
 */
export async function rasterizeToFit(render: RenderPage, page: number, maxBytes: number, baseName: string): Promise<File> {
  for (const edge of RASTER_LONG_EDGES) {
    const blob = await render(page, edge);
    if (blob.size <= maxBytes) {
      const ext = blob.type === 'image/webp' ? 'webp' : blob.type === 'image/png' ? 'png' : 'jpg';
      return new File([blob], `${baseName}-page${page}.${ext}`, { type: blob.type });
    }
  }
  throw new PdfTooLargeError();
}

export interface PdfDocument {
  pageCount: number;
  render: RenderPage;
  destroy: () => void;
}

function canvasToBlob(canvas: HTMLCanvasElement, type: string): Promise<Blob | null> {
  return new Promise((resolve) => canvas.toBlob(resolve, type, QUALITY));
}

/**
 * Encode as WebP. A browser that cannot encode WebP hands back a PNG instead,
 * which is far larger for a floor plan, so fall back to JPEG there.
 */
async function encode(canvas: HTMLCanvasElement): Promise<Blob> {
  const webp = await canvasToBlob(canvas, 'image/webp');
  if (webp && webp.type === 'image/webp') return webp;
  const jpeg = await canvasToBlob(canvas, 'image/jpeg');
  if (jpeg) return jpeg;
  throw new Error('This browser could not convert the PDF page to an image');
}

/**
 * An image over the upload limit (a full-screen Retina screenshot is often
 * 5–10 MB as PNG) is re-encoded through the same size steps as a PDF page,
 * never scaled up. An image already under the limit goes up untouched.
 */
export async function shrinkImage(file: File, maxBytes: number): Promise<File> {
  if (file.size <= maxBytes) return file;
  const bitmap = await createImageBitmap(file);
  try {
    const render: RenderPage = async (_page, longEdge) => {
      const scale = Math.min(1, scaleForLongEdge(bitmap.width, bitmap.height, longEdge));
      const canvas = document.createElement('canvas');
      canvas.width = Math.round(bitmap.width * scale);
      canvas.height = Math.round(bitmap.height * scale);
      const ctx = canvas.getContext('2d');
      if (!ctx) throw new Error('This browser could not resize the image');
      ctx.fillStyle = '#ffffff';
      ctx.fillRect(0, 0, canvas.width, canvas.height);
      ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
      return encode(canvas);
    };
    return await rasterizeToFit(render, 1, maxBytes, file.name.replace(/\.[^.]+$/, '') || 'map');
  } finally {
    bitmap.close();
  }
}

export async function openPdf(file: Blob): Promise<PdfDocument> {
  const [pdfjs, worker] = await Promise.all([
    import('pdfjs-dist/legacy/build/pdf.mjs'),
    import('pdfjs-dist/legacy/build/pdf.worker.min.mjs?url'),
  ]);
  pdfjs.GlobalWorkerOptions.workerSrc = worker.default;

  const task = pdfjs.getDocument({ data: new Uint8Array(await file.arrayBuffer()) });
  const doc = await task.promise;

  const render: RenderPage = async (pageNumber, longEdge) => {
    const page = await doc.getPage(pageNumber);
    try {
      const base = page.getViewport({ scale: 1 });
      const viewport = page.getViewport({ scale: scaleForLongEdge(base.width, base.height, longEdge) });
      const canvas = document.createElement('canvas');
      canvas.width = Math.round(viewport.width);
      canvas.height = Math.round(viewport.height);
      // A PDF page is transparent; paint it white so JPEG and the map look right.
      await page.render({ canvas, viewport, background: '#ffffff' }).promise;
      const blob = await encode(canvas);
      canvas.width = 0;
      canvas.height = 0;
      return blob;
    } finally {
      page.cleanup();
    }
  };

  return { pageCount: doc.numPages, render, destroy: () => void task.destroy() };
}
