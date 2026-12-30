import { useMemo } from 'react';
import type { TagInfo } from '@/stores/tagStore';
import { getAssetReconciliationStats } from '@/utils/reconciliationUtils';

/**
 * The Scan page's counts. They narrow with the search but not with the count
 * filters, so choosing one filter never shrinks the other counts.
 */
export function useScanCounts(searchedTags: TagInfo[], saveableCount: number, hasReconciliation: boolean) {
  return useMemo(() => {
    if (hasReconciliation) {
      // Asset-level: group by assetIdentifier, Found if ANY of its tags was found.
      const reconItems = searchedTags
        .filter(t => t.reconciled !== null && t.reconciled !== undefined)
        .map(t => ({
          epc: t.epc,
          assetIdentifier: t.assetIdentifier,
          found: t.reconciled === true,
          count: t.count,
        }));
      const assetStats = getAssetReconciliationStats(reconItems);
      const notListed = searchedTags.filter(t =>
        t.reconciled === null || t.reconciled === undefined
      ).length;

      return {
        total: searchedTags.length,
        totalScanned: searchedTags.filter(t => t.source !== 'reconciliation').length,
        found: assetStats.foundAssets,
        missing: assetStats.missingAssets,
        notListed,
        hasReconciliation,
        saveable: saveableCount,
      };
    }

    return {
      total: searchedTags.length,
      totalScanned: searchedTags.length,
      found: 0,
      missing: 0,
      notListed: searchedTags.length,
      hasReconciliation: false,
      saveable: saveableCount,
    };
  }, [searchedTags, saveableCount, hasReconciliation]);
}
