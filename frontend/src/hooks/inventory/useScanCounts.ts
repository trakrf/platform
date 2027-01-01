import { useMemo } from 'react';
import type { TagInfo } from '@/stores/tagStore';
import { getAssetReconciliationStats } from '@/utils/reconciliationUtils';

/** Found and missing assets of the CSV, among these tags. */
function csvCounts(tags: TagInfo[]) {
  // Asset-level: group by assetIdentifier, Found if ANY of its tags was found.
  const reconItems = tags
    .filter(t => t.reconciled !== null && t.reconciled !== undefined)
    .map(t => ({
      epc: t.epc,
      assetIdentifier: t.assetIdentifier,
      found: t.reconciled === true,
      count: t.count,
    }));
  const { foundAssets, missingAssets } = getAssetReconciliationStats(reconItems);
  return { found: foundAssets, missing: missingAssets };
}

/**
 * The Scan page's counts. The tiles narrow with the search but not with the
 * count filters, so choosing one filter never shrinks the other counts. The CSV
 * progress (`csvFound`, `csvMissing`) covers the whole CSV whatever the search,
 * so a search cannot make an unfinished check look complete. `assets` is the
 * scanned assets for the live strip, one per asset, before the count filters.
 */
export function useScanCounts(allTags: TagInfo[], searchedTags: TagInfo[], saveableCount: number, hasReconciliation: boolean) {
  return useMemo(() => {
    const scanned = searchedTags.filter(t => t.source !== 'reconciliation');
    const assets = new Set(scanned.filter(t => t.type === 'asset' && t.assetIdentifier).map(t => t.assetIdentifier)).size;

    if (hasReconciliation) {
      const searched = csvCounts(searchedTags);
      const all = csvCounts(allTags);
      const notListed = searchedTags.filter(t =>
        t.reconciled === null || t.reconciled === undefined
      ).length;

      return {
        total: searchedTags.length,
        totalScanned: scanned.length,
        assets,
        found: searched.found,
        missing: searched.missing,
        csvFound: all.found,
        csvMissing: all.missing,
        notListed,
        hasReconciliation,
        saveable: saveableCount,
      };
    }

    return {
      total: searchedTags.length,
      totalScanned: searchedTags.length,
      assets,
      found: 0,
      missing: 0,
      csvFound: 0,
      csvMissing: 0,
      notListed: searchedTags.length,
      hasReconciliation: false,
      saveable: saveableCount,
    };
  }, [allTags, searchedTags, saveableCount, hasReconciliation]);
}
