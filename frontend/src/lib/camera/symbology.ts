/**
 * Camera symbologies.
 *
 * The formats we ask the decoder for, and how each maps to the symbology names
 * the CS108 parser already emits (worker/cs108/barcode/parser.ts), so a camera
 * read and a sled read look the same downstream.
 */
import type { BarcodeFormat } from 'barcode-detector/ponyfill';

export const CAMERA_FORMATS: BarcodeFormat[] = [
  'code_128',
  'qr_code',
  'data_matrix',
  'ean_13',
  'ean_8',
  'upc_a',
  'upc_e',
  'code_39',
  'itf',
];

const SYMBOLOGY: Record<string, string> = {
  code_128: 'Code 128',
  qr_code: 'QR Code',
  data_matrix: 'Data Matrix',
  ean_13: 'EAN/UPC',
  ean_8: 'EAN/UPC',
  upc_a: 'EAN/UPC',
  upc_e: 'EAN/UPC',
  code_39: 'Code 39',
  itf: 'Interleaved 2 of 5',
};

export function toSymbology(format: string): string {
  return SYMBOLOGY[format] ?? format;
}
