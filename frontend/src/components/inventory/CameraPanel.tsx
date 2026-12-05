import { Camera } from 'lucide-react';

/**
 * Camera mode's panel on the Scan and Kits screens (TRA-1331).
 *
 * Placeholder for part 1 (TRA-1333): Camera mode is selectable and routes its
 * reads like barcode reads, but nothing decodes yet. Part 2 (TRA-1334)
 * replaces this with the viewfinder.
 */
export function CameraPanel() {
  return (
    <div
      data-testid="camera-panel"
      className="flex items-center gap-3 rounded-lg border border-dashed border-gray-300 dark:border-gray-600 bg-gray-50 dark:bg-gray-900/40 px-4 py-6 text-gray-600 dark:text-gray-400"
    >
      <Camera className="w-6 h-6 flex-shrink-0" aria-hidden="true" />
      <div>
        <p className="font-medium text-gray-900 dark:text-gray-100">Camera coming soon</p>
        <p className="text-sm">Scanning barcodes with your device&apos;s camera, no reader needed.</p>
      </div>
    </div>
  );
}
