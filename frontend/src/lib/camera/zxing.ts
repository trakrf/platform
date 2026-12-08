/**
 * Lazy barcode decoder for camera scanning (TRA-1334).
 *
 * The barcode-detector ponyfill wraps zxing-wasm behind the standard
 * BarcodeDetector API. Two choices here:
 *
 *   - Dynamic import, so the ~1 MB wasm and its glue only load when someone
 *     actually opens Camera mode.
 *   - Self-hosted wasm. zxing-wasm fetches its binary from a CDN by default;
 *     `?url` makes Vite emit it under /assets/ (served as application/wasm
 *     with the immutable cache) and `locateFile` points the loader there.
 */
import wasmUrl from 'zxing-wasm/reader/zxing_reader.wasm?url';

export type DetectorModule = typeof import('barcode-detector/ponyfill');

let pending: Promise<DetectorModule> | null = null;

export function loadBarcodeDetector(): Promise<DetectorModule> {
  if (!pending) {
    pending = import('barcode-detector/ponyfill')
      .then((mod) => {
        mod.prepareZXingModule({
          overrides: {
            locateFile: (path: string, prefix: string) =>
              path.endsWith('.wasm') ? wasmUrl : prefix + path,
          },
        });
        return mod;
      })
      .catch((err) => {
        // Let the next attempt retry rather than caching the failure.
        pending = null;
        throw err;
      });
  }
  return pending;
}
