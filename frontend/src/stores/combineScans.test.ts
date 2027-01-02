import { describe, expect, it } from 'vitest';
import { combineScans } from './combineScans';
import type { TagInfo } from './tagStore';

const row = (epc: string, source: TagInfo['source'], timestamp?: number): TagInfo => ({
  epc,
  source,
  timestamp,
  count: timestamp ? 1 : 0,
  type: 'unknown',
  reconciled: source === 'reconciliation' ? false : undefined,
});
const combine = (own: TagInfo[], saved: TagInfo[]) =>
  combineScans({ tags: own, clearedAt: 0 }, { tags: saved, clearedAt: 0 }, false);

describe('combineScans with barcodes', () => {
  it('keeps barcodes that differ by a leading zero', () => {
    const tags = combine([row('0A12', 'barcode', 1)], [row('A12', 'barcode', 2), row('0A12', 'barcode', 3)]);
    expect(tags.map((t) => t.epc).sort()).toEqual(['0A12', 'A12']);
  });

  it('combines a barcode with its reconciliation row from the other tab', () => {
    const barcode = row('0A12', 'barcode', 1);
    const fileRow = row('A12', 'reconciliation');
    for (const tags of [combine([barcode], [fileRow]), combine([fileRow], [barcode])]) {
      expect(tags).toMatchObject([{ epc: '0A12', source: 'barcode', reconciled: true }]);
    }
  });

  it('does not drop a tag read that already took the reconciliation row', () => {
    const tags = combine([row('A12', 'reconciliation')], [row('0000A12', 'rfid', 1), row('0A12', 'barcode', 2)]);
    expect(tags.map((t) => t.epc).sort()).toEqual(['0000A12', '0A12']);
  });
});
