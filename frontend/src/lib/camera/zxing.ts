/**
 * Lazy barcode decoder for camera scanning.
 *
 * The barcode-detector ponyfill wraps zxing-wasm behind the standard
 * BarcodeDetector API. Choices here:
 *
 *   - Dynamic import, so the ~1 MB wasm and its glue only load when someone
 *     actually opens Camera mode.
 *   - Self-hosted wasm. zxing-wasm fetches its binary from a CDN by default;
 *     `?url` makes Vite emit it under /assets/ (served as application/wasm
 *     with the immutable cache) and `locateFile` points the loader there.
 *   - The wasm is loaded here, not on the first detect(). A 404, a wrong MIME
 *     type or a CSP block then rejects this promise and the scanner shows an
 *     error, instead of every frame failing quietly.
 *
 * The wasm comes from our own zxing-wasm dependency, the JS glue from
 * barcode-detector's. They must be the same version, so bump the two
 * together. assertSameZXingVersion refuses a mismatch at runtime, and
 * zxing.test.ts fails on one in CI.
 */
import wasmUrl from 'zxing-wasm/reader/zxing_reader.wasm?url';

export type DetectorModule = typeof import('barcode-detector/ponyfill');

export function assertSameZXingVersion(glue: string, wasm: string): void {
  if (glue !== wasm) {
    throw new Error(
      `barcode-detector uses zxing-wasm ${glue} but the app ships the ${wasm} wasm; pin both to the same version`,
    );
  }
}

let pending: Promise<DetectorModule> | null = null;

export function loadBarcodeDetector(): Promise<DetectorModule> {
  if (!pending) {
    pending = Promise.all([import('barcode-detector/ponyfill'), import('zxing-wasm/reader')])
      .then(async ([mod, zxing]) => {
        assertSameZXingVersion(mod.ZXING_WASM_VERSION, zxing.ZXING_WASM_VERSION);
        await mod.prepareZXingModule({
          overrides: {
            locateFile: (path: string, prefix: string) =>
              path.endsWith('.wasm') ? wasmUrl : prefix + path,
          },
          fireImmediately: true,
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
