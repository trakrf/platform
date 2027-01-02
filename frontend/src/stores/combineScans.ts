import { getMatchingKey, getRowKey } from '@/utils/reconciliationUtils';
import type { TagInfo } from './tagStore';

interface Scan {
  tags: TagInfo[];
  clearedAt: number;
}

/**
 * This tab's scan plus the one another tab saved. Neither is always the newer one:
 * any change in a tab, such as sorting, saves that tab's whole list. This tab's own
 * tags all stay. The other tab's are left out if this tab cleared its list after
 * they were read, or a save would record them again.
 */
export function combineScans(own: Scan, saved: Scan, showLeadingZeros: boolean): TagInfo[] {
  const key = (tag: TagInfo) => getRowKey(tag, showLeadingZeros);
  const fileKey = (tag: TagInfo) => getMatchingKey(tag.epc, showLeadingZeros);
  const combined = new Map(own.tags.map((tag) => [key(tag), tag]));
  // A barcode read in one tab and its row from a reconciliation file in the other.
  const fileRows = new Map(own.tags.filter((tag) => tag.source === 'reconciliation').map((tag) => [fileKey(tag), tag]));
  const barcodes = new Map(own.tags.filter((tag) => tag.source === 'barcode').map((tag) => [fileKey(tag), tag]));
  const counterpart = (tag: TagInfo) => {
    const rows = { barcode: fileRows, reconciliation: barcodes }[tag.source as string];
    const row = rows?.get(fileKey(tag));
    // Not one that an earlier row has already been combined with.
    return row && combined.get(key(row)) === row ? row : undefined;
  };
  for (const theirs of saved.tags) {
    // A row from a reconciliation file that was never read has no time of its own.
    const current = theirs.timestamp ? theirs.timestamp > own.clearedAt : saved.clearedAt >= own.clearedAt;
    if (!current) continue;
    const ours = combined.get(key(theirs)) ?? counterpart(theirs);
    if (!ours) {
      combined.set(key(theirs), theirs);
      continue;
    }
    const both = combineTag(ours, theirs);
    if (key(both) !== key(ours)) combined.delete(key(ours));
    combined.set(key(both), both);
  }
  return [...combined.values()];
}

/** The latest read, with what only the other one has. */
function combineTag(ours: TagInfo, theirs: TagInfo): TagInfo {
  const [latest, other] = (theirs.timestamp ?? 0) > (ours.timestamp ?? 0) ? [theirs, ours] : [ours, theirs];
  return {
    ...latest,
    // On the file in one tab and read in the other: found.
    reconciled: latest.reconciled ?? (other.reconciled == null ? latest.reconciled : true),
    assetIdentifier: latest.assetIdentifier ?? other.assetIdentifier,
    description: latest.description ?? other.description,
    // The file's own text, which clearEnrichment puts back.
    reconciliationAssetIdentifier: latest.reconciliationAssetIdentifier ?? other.reconciliationAssetIdentifier,
    reconciliationDescription: latest.reconciliationDescription ?? other.reconciliationDescription,
    location: latest.location ?? other.location,
    // A tag can refuse this read, so one that worked is kept, as in addTags.
    tid: latest.tid ?? other.tid,
    userData: latest.userData ?? other.userData,
  };
}
