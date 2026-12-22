/**
 * A Playwright `test` whose browser has a barcode in front of its camera.
 *
 * Chromium can play a video file as the camera. The video is made here from a
 * barcode value, so there is no binary in the repo, nothing to install, and
 * each worker gets a value of its own.
 *
 * The launch flags apply only to specs that import `test` from this file.
 */
import { test as base } from '@playwright/test';
import { randomBytes } from 'node:crypto';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { prepareZXingModule, writeBarcode } from 'zxing-wasm/writer';

const WIDTH = 640;
const HEIGHT = 480;
const FPS = 10;
/** Chromium loops the file, so a still picture needs only a few frames. */
const FRAMES = 5;

const BLACK = 16;
const WHITE = 235;
const NO_COLOUR = 128;

const require = createRequire(import.meta.url);

/** One frame with `value` as a Code 128 barcode, centred on white. */
async function barcodeFrame(value: string): Promise<Buffer> {
  // Read the wasm from node_modules: zxing-wasm fetches it from a CDN otherwise.
  const wasm = await readFile(require.resolve('zxing-wasm/writer/zxing_writer.wasm'));
  prepareZXingModule({ overrides: { wasmBinary: new Uint8Array(wasm).buffer } });

  const { symbol, error } = await writeBarcode(value, { format: 'Code128', scale: 1 });
  if (error) throw new Error(`could not encode "${value}" as a barcode: ${error}`);

  // Whole pixels per bar, with a margin for the quiet zone a decoder needs.
  const scale = Math.floor((WIDTH * 0.85) / symbol.width);
  if (scale < 2) throw new Error(`"${value}" is too long to draw readably at ${WIDTH}px`);

  const luma = Buffer.alloc(WIDTH * HEIGHT, WHITE);
  const left = Math.floor((WIDTH - symbol.width * scale) / 2);
  for (let y = HEIGHT / 4; y < (HEIGHT * 3) / 4; y++) {
    for (let x = 0; x < symbol.width * scale; x++) {
      // The first row is enough: a 1D barcode is the same all the way down.
      if (symbol.data[Math.floor(x / scale)] < 128) luma[y * WIDTH + left + x] = BLACK;
    }
  }
  return Buffer.concat([luma, Buffer.alloc((WIDTH * HEIGHT) / 2, NO_COLOUR)]);
}

/** Writes `value` as an uncompressed Y4M video, the format Chromium plays. */
async function writeBarcodeVideo(path: string, value: string): Promise<void> {
  const frame = Buffer.concat([Buffer.from('FRAME\n'), await barcodeFrame(value)]);
  const header = Buffer.from(`YUV4MPEG2 W${WIDTH} H${HEIGHT} F${FPS}:1 Ip A1:1 C420\n`);
  await writeFile(path, Buffer.concat([header, ...Array<Buffer>(FRAMES).fill(frame)]));
}

export const test = base.extend<object, { cameraBarcode: string }>({
  /** The value on the label the camera sees. Letters first, so it is not an EPC. */
  cameraBarcode: [
    // eslint-disable-next-line no-empty-pattern
    async ({}, use) => {
      await use(`CAM${randomBytes(4).toString('hex').toUpperCase()}`);
    },
    { scope: 'worker' },
  ],

  launchOptions: [
    async ({ launchOptions, cameraBarcode }, use) => {
      const dir = await mkdtemp(join(tmpdir(), 'fake-camera-'));
      try {
        const video = join(dir, 'barcode.y4m');
        await writeBarcodeVideo(video, cameraBarcode);
        await use({
          ...launchOptions,
          args: [
            ...(launchOptions.args ?? []),
            '--use-fake-device-for-media-stream',
            // Answers the camera permission prompt.
            '--use-fake-ui-for-media-stream',
            `--use-file-for-fake-video-capture=${video}`,
          ],
        });
      } finally {
        await rm(dir, { recursive: true, force: true });
      }
    },
    { scope: 'worker' },
  ],
});

export { expect } from '@playwright/test';
