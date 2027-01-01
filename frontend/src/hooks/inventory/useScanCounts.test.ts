import { describe, it, expect } from 'vitest';
import { renderHook } from '@testing-library/react';
import { useScanCounts } from './useScanCounts';
import type { TagInfo } from '@/stores/tagStore';

const tag = (epc: string, extra: Partial<TagInfo> = {}): TagInfo => ({
  epc,
  displayEpc: epc,
  rssi: -40,
  count: 1,
  timestamp: 0,
  source: 'scan',
  type: 'unknown',
  ...extra,
});

describe('useScanCounts', () => {
  it('counts the scanned assets itself, one per asset, whatever Save would take', () => {
    const tags = [
      tag('E1', { type: 'asset', assetIdentifier: 'A-1' }),
      tag('E2', { type: 'asset', assetIdentifier: 'A-1' }), // a second tag on the same asset
      tag('E3', { type: 'asset', assetIdentifier: 'A-2' }),
      tag('E4', { type: 'asset', assetIdentifier: 'A-3', source: 'reconciliation', reconciled: false }), // only on the CSV
      tag('E5'),
    ];
    // A tile filter can leave Save with nothing; the live count must not follow it.
    const { result } = renderHook(() => useScanCounts(tags, tags, 0, true));
    expect(result.current.assets).toBe(2);
  });

  it('measures the CSV progress on the whole list, not on the search', () => {
    const all = [
      tag('E1', { assetIdentifier: 'A-1', reconciled: true }),
      tag('E2', { assetIdentifier: 'A-2', reconciled: true }),
      tag('E3', { assetIdentifier: 'A-3', reconciled: false }),
      tag('E4', { assetIdentifier: 'A-4', reconciled: false }),
    ];
    const searched = all.slice(2); // a search that matches only missing rows
    const { result } = renderHook(() => useScanCounts(all, searched, 0, true));
    expect(result.current.csvFound).toBe(2);
    expect(result.current.csvMissing).toBe(2);
    // The tiles still follow the search.
    expect(result.current.found).toBe(0);
    expect(result.current.missing).toBe(2);
  });
});
