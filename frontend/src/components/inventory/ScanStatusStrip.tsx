interface ScanLiveStatusProps {
  tags: number;
  assets: number;
}

/** Shown while a reader round runs, so the counts are visible without the list. */
export function ScanLiveStatus({ tags, assets }: ScanLiveStatusProps) {
  return (
    <div className="flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 dark:border-red-800 dark:bg-red-900/20"
    >
      <span className="relative flex w-2.5 h-2.5 flex-shrink-0">
        <span className="absolute inset-0 rounded-full bg-red-500 opacity-60 motion-safe:animate-ping" />
        <span className="relative w-2.5 h-2.5 rounded-full bg-red-500" />
      </span>
      <span className="text-sm font-medium text-red-800 dark:text-red-200">Reading…</span>
      <span className="text-sm text-red-700 dark:text-red-300 tabular-nums truncate">
        {tags} {tags === 1 ? 'tag' : 'tags'} · {assets} {assets === 1 ? 'asset' : 'assets'}
      </span>
    </div>
  );
}

interface ReconcileProgressProps {
  found: number;
  missing: number;
}

/** How much of the reconciliation CSV has been read so far. */
export function ReconcileProgress({ found, missing }: ReconcileProgressProps) {
  const listed = found + missing;
  if (listed === 0) return null;
  const foundPct = (found / listed) * 100;

  return (
    <div className="flex items-center gap-3 rounded-lg border border-gray-200 bg-white px-3 py-2 dark:border-gray-700 dark:bg-gray-800">
      <span className="text-sm text-gray-600 dark:text-gray-300 whitespace-nowrap">
        CSV: <b className="text-gray-900 dark:text-gray-100 tabular-nums">{found} of {listed}</b> found
      </span>
      <div
        role="progressbar"
        aria-label="CSV assets found"
        aria-valuemin={0}
        aria-valuemax={listed}
        aria-valuenow={found}
        className="flex-1 h-2 rounded-full bg-red-300 dark:bg-red-900/60 overflow-hidden"
      >
        <div className="h-full bg-green-500 transition-[width] duration-300" style={{ width: `${foundPct}%` }} />
      </div>
    </div>
  );
}

interface ScanStatusProps {
  /** A reader round is running. */
  live: boolean;
  stats: { totalScanned: number; assets: number; csvFound: number; csvMissing: number; hasReconciliation: boolean };
}

/** The toolbar's status rows: the live strip while scanning, the CSV progress while reconciling. */
export function ScanStatus({ live, stats }: ScanStatusProps) {
  if (!live && !stats.hasReconciliation) return null;
  return (
    <div className="space-y-2">
      {live && <ScanLiveStatus tags={stats.totalScanned} assets={stats.assets} />}
      {stats.hasReconciliation && <ReconcileProgress found={stats.csvFound} missing={stats.csvMissing} />}
    </div>
  );
}
