import { describe, it, expect, vi, beforeEach } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

const ponyfill = vi.hoisted(() => ({
  ZXING_WASM_VERSION: '3.1.8',
  prepareZXingModule: vi.fn(),
}));
const reader = vi.hoisted(() => ({ ZXING_WASM_VERSION: '3.1.8' }));

vi.mock('barcode-detector/ponyfill', () => ponyfill);
vi.mock('zxing-wasm/reader', () => reader);

import { assertSameZXingVersion, loadBarcodeDetector } from './zxing';

beforeEach(() => {
  ponyfill.ZXING_WASM_VERSION = '3.1.8';
  reader.ZXING_WASM_VERSION = '3.1.8';
  ponyfill.prepareZXingModule.mockReset().mockResolvedValue({});
});

function readJson(path: string) {
  return JSON.parse(readFileSync(resolve(__dirname, '../../..', path), 'utf8'));
}

describe('zxing-wasm versions', () => {
  it('pins zxing-wasm to the version barcode-detector depends on', () => {
    const app = readJson('package.json');
    const detector = readJson('node_modules/barcode-detector/package.json');
    expect(app.dependencies['zxing-wasm']).toBe(detector.dependencies['zxing-wasm']);
  });

  it('refuses a glue and wasm version mismatch', () => {
    expect(() => assertSameZXingVersion('3.2.0', '3.1.8')).toThrow(/3\.2\.0.*3\.1\.8/);
    expect(() => assertSameZXingVersion('3.1.8', '3.1.8')).not.toThrow();
  });
});

describe('loadBarcodeDetector', () => {
  it('loads the wasm up front from the self-hosted URL', async () => {
    await loadBarcodeDetector();
    const options = ponyfill.prepareZXingModule.mock.calls[0][0];
    expect(options.fireImmediately).toBe(true);
    expect(options.overrides.locateFile('zxing_reader.wasm', '/cdn/')).not.toContain('/cdn/');
    expect(options.overrides.locateFile('other.js', '/cdn/')).toBe('/cdn/other.js');
  });

  it('rejects when the wasm cannot load, then retries on the next call', async () => {
    vi.resetModules();
    const { loadBarcodeDetector: load } = await import('./zxing');
    ponyfill.prepareZXingModule.mockRejectedValueOnce(new Error('wasm 404'));

    await expect(load()).rejects.toThrow('wasm 404');
    await expect(load()).resolves.toBeDefined();
  });

  it('rejects when barcode-detector expects a different zxing-wasm', async () => {
    vi.resetModules();
    const { loadBarcodeDetector: load } = await import('./zxing');
    ponyfill.ZXING_WASM_VERSION = '3.2.0';

    await expect(load()).rejects.toThrow(/pin both to the same version/);
    expect(ponyfill.prepareZXingModule).not.toHaveBeenCalled();
  });
});
