import { Package2, Search } from 'lucide-react';

interface ScanEmptyStateProps {
  /** `empty`: nothing scanned yet. `filtered`: nothing matches the search or filters. */
  kind: 'empty' | 'filtered';
  isScanning?: boolean;
  isCamera?: boolean;
}

/** What the Scan list shows in place of rows. */
export function ScanEmptyState({ kind, isScanning = false, isCamera = false }: ScanEmptyStateProps) {
  const Icon = kind === 'empty' ? Package2 : Search;
  const title = kind === 'filtered'
    ? 'No items match your filters'
    : isScanning ? 'Searching for items...' : 'No items scanned';
  const hint = kind === 'filtered'
    ? 'Try adjusting your search or status filter'
    : isCamera
      ? 'Barcodes read by the camera will appear here'
      : isScanning
        ? 'Scan in progress, items will appear here'
        : 'Press and hold trigger button to start scanning';

  return (
    <div className="flex-1 flex items-center justify-center p-12">
      <div className="text-center">
        <div className="w-16 h-16 bg-gray-100 dark:bg-gray-700 rounded-lg flex items-center justify-center mx-auto mb-4">
          <Icon className="w-8 h-8 text-gray-400 dark:text-gray-500" />
        </div>
        <h3 className="text-lg font-semibold text-gray-900 dark:text-gray-100 mb-2">{title}</h3>
        <p className="text-gray-500 dark:text-gray-400">{hint}</p>
      </div>
    </div>
  );
}
