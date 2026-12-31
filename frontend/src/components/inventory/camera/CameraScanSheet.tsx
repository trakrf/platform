import { ChevronLeft, ChevronRight, Filter } from 'lucide-react';
import type { TagInfo } from '@/stores/tagStore';
import type { Location } from '@/types/locations';
import type { ExportFormat } from '@/types/export';
import { ErrorBanner } from '@/components/banners/ErrorBanner';
import { InventorySearchBar } from '../InventorySearchBar';
import { LocationBar } from '../LocationBar';
import { SaveButton } from '../ScanButtons';
import { ScanMoreMenu } from '../ScanMoreMenu';
import { ReconcileProgress } from '../ScanStatusStrip';
import { CameraSheet } from './CameraSheet';
import { CameraSheetRow } from './CameraSheetRow';

export interface CameraScanSheetProps {
  filteredTags: TagInfo[];
  paginatedTags: TagInfo[];
  hasReconciliation: boolean;
  stats: { totalScanned: number; saveable: number; found: number; missing: number; hasReconciliation: boolean };
  statusFilters: Set<string>;
  onClearFilters: () => void;
  searchTerm: string;
  onSearchChange: (value: string) => void;
  currentPage: number;
  totalPages: number;
  onPrevious: () => void;
  onNext: () => void;
  error: string | null;
  location: {
    detectedLocation: { id: number; name: string } | null;
    detectionMethod: 'tag' | 'manual' | 'barcode' | null;
    selectedLocationId: number | null;
    onLocationChange: (locationId: number | null) => void;
    locations: Location[];
    isAuthenticated: boolean;
  };
  menu: {
    onUploadCSV: () => void;
    isProcessingCSV: boolean;
    onShareFormatSelect: (format: ExportFormat) => void;
    hasItems: boolean;
    onOpenSettings: (opener: HTMLElement | null) => void;
    onClearInventory: () => void;
    showClearPulse: boolean;
    onClearPulseEnd: () => void;
  };
  save: { onSave: () => void; isSaveDisabled: boolean; isSaving: boolean; saveableCount: number; saveTitle: string };
  onAssetUpdated?: () => void;
}

/** The phone camera's sheet: the count, location and actions on top, the reads under them. */
export function CameraScanSheet(props: CameraScanSheetProps) {
  const { filteredTags, paginatedTags, hasReconciliation, stats, statusFilters, searchTerm } = props;
  const listed = stats.found + stats.missing;
  const pagerButton = 'h-9 w-9 flex items-center justify-center text-gray-600 dark:text-gray-300 disabled:opacity-30';

  return (
    <CameraSheet
      rowCount={paginatedTags.length}
      header={(mode, dragProps) => {
        // Low on the screen the menus open upward, so they stay in view.
        const menuPlacement = mode === 'full' ? 'down' : 'up';
        return (
          <div className="pb-2">
            <div {...dragProps} className={`flex items-center gap-2 px-4 pb-2 ${dragProps.className}`}>
              <p className="flex-1 min-w-0 text-lg font-semibold text-gray-900 dark:text-gray-100 tabular-nums truncate">
                {stats.hasReconciliation ? `${stats.found} of ${listed} found` : `${stats.totalScanned} scanned`}
              </p>
              <ScanMoreMenu {...props.menu} includeAudio={false} menuPlacement={menuPlacement} />
              <SaveButton
                onSave={props.save.onSave}
                disabled={props.save.isSaveDisabled}
                isSaving={props.save.isSaving}
                count={props.save.saveableCount}
                title={props.save.saveTitle}
                large
              />
            </div>
            {stats.hasReconciliation && (
              <div className="px-4 pb-2">
                <ReconcileProgress found={stats.found} missing={stats.missing} />
              </div>
            )}
            <LocationBar {...props.location} menuPlacement={menuPlacement} />
            {statusFilters.size > 0 && (
              <div className="flex items-center gap-2 px-4 pt-2 text-sm text-gray-600 dark:text-gray-300">
                <Filter className="w-4 h-4 flex-shrink-0" aria-hidden="true" />
                <span>Filtered</span>
                <button
                  type="button"
                  onClick={props.onClearFilters}
                  className="font-medium text-blue-600 hover:text-blue-800 dark:text-blue-400"
                >
                  Show all
                </button>
              </div>
            )}
            {props.error && (
              <div className="px-4 pt-2">
                <ErrorBanner error={props.error} />
              </div>
            )}
          </div>
        );
      }}
    >
      {(mode) => (
        <>
          {(mode === 'full' || searchTerm !== '') && (
            <div className="sticky top-0 bg-white dark:bg-gray-800 px-4 py-2">
              <InventorySearchBar value={searchTerm} onChange={props.onSearchChange} />
            </div>
          )}
          {filteredTags.length === 0 ? (
            <p className="px-4 py-6 text-center text-sm text-gray-500 dark:text-gray-400">
              {/* Location tags never show as rows, so only a filter can hide every read. */}
              {statusFilters.size > 0 || searchTerm !== ''
                ? 'No items match your filters'
                : 'Barcodes read by the camera will appear here'}
            </p>
          ) : (
            <>
              {paginatedTags.map((tag) => (
                <CameraSheetRow key={tag.epc} tag={tag} hasReconciliation={hasReconciliation} onAssetUpdated={props.onAssetUpdated} />
              ))}
              {(props.totalPages > 1 || props.currentPage > 1) && (
                <div className="flex items-center justify-center gap-2 py-2">
                  <button type="button" onClick={props.onPrevious} disabled={props.currentPage <= 1} aria-label="Previous page" className={pagerButton}>
                    <ChevronLeft className="w-4 h-4" />
                  </button>
                  <span className="text-sm tabular-nums text-gray-700 dark:text-gray-200">
                    {props.currentPage}/{props.totalPages}
                  </span>
                  <button type="button" onClick={props.onNext} disabled={props.currentPage >= props.totalPages} aria-label="Next page" className={pagerButton}>
                    <ChevronRight className="w-4 h-4" />
                  </button>
                </div>
              )}
            </>
          )}
        </>
      )}
    </CameraSheet>
  );
}
