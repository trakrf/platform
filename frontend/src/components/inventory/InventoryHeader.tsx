import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Search, Upload } from 'lucide-react';
import type { ExportFormat } from '@/types/export';
import { InventorySearchBar } from './InventorySearchBar';
import { ScanModeToggle } from './ScanModeToggle';
import { ScanMoreMenu } from './ScanMoreMenu';
import { SaveButton, StartStopButton } from './ScanButtons';
import { ShareButton } from '@/components/ShareButton';
import { useUIStore } from '@/stores/uiStore';
import { useTagStore } from '@/stores';
import { useMediaQuery } from '@/hooks/useMediaQuery';

interface InventoryHeaderProps {
  searchTerm: string;
  onSearchChange: (value: string) => void;
  onUploadCSV: () => void;
  onClearInventory: () => void;
  onToggleAudio: () => void;
  isAudioEnabled: boolean;
  isProcessingCSV: boolean;
  onShareFormatSelect: (format: ExportFormat) => void;
  hasItems: boolean;
  readerState: string;
  onOpenSettings: (opener: HTMLElement | null) => void;
  onSave: () => void;
  isSaveDisabled: boolean;
  isSaving?: boolean;
  saveableCount: number;
  saveTitle: string;
  showClearPulse?: boolean;
  onClearPulseEnd?: () => void;
  /** The live scan strip and the CSV progress, between the top row and the counts. */
  status?: ReactNode;
  /** The count tiles, shown last. */
  counts?: ReactNode;
}

/**
 * The Scan toolbar, laid out like the Assets one: mode and search on the left,
 * actions on the right, the count tiles below. It stays at the top while the
 * list scrolls, or only its first row does on a screen too short for all of it.
 * On a phone, Start and Save move to the bottom bar, search opens
 * from an icon and Reconcile and Share go into the ⋯ menu.
 */
export function InventoryHeader({
  searchTerm,
  onSearchChange,
  onUploadCSV,
  onClearInventory,
  onToggleAudio,
  isAudioEnabled,
  isProcessingCSV,
  onShareFormatSelect,
  hasItems,
  readerState,
  onOpenSettings,
  onSave,
  isSaveDisabled,
  isSaving = false,
  saveableCount,
  saveTitle,
  showClearPulse = false,
  onClearPulseEnd,
  status,
  counts,
}: InventoryHeaderProps) {
  const isWide = useMediaQuery('(min-width: 768px)');
  const isLarge = useMediaQuery('(min-width: 1024px)');
  // A phone held sideways: pinning the status rows and the tiles too would
  // leave no room for the list, so only the first row stays at the top.
  const isShort = useMediaQuery('(max-height: 500px)');
  // Camera mode has no reader round to start or stop.
  const isCamera = useUIStore((state) => state.scanTabMode) === 'camera';
  const pageSize = useTagStore((state) => state.pageSize);
  const setPageSize = useTagStore((state) => state.setPageSize);
  const [searchOpen, setSearchOpen] = useState(false);
  const showPhoneSearch = !isWide && (searchOpen || searchTerm !== '');
  // A box shown for its text (typed on a wide screen, then turned to portrait)
  // stays open when the text is deleted, instead of going away mid-typing.
  useEffect(() => {
    if (!isWide && searchTerm !== '') setSearchOpen(true);
  }, [isWide, searchTerm]);

  // The table's column header sticks just below this toolbar, so it needs the
  // toolbar's height, which changes with the tiles and the phone search row.
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = ref.current;
    const host = el?.parentElement;
    if (!el || !host || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      host.style.setProperty('--scan-toolbar-h', `${el.offsetHeight}px`);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const below = (status || counts) && (
    <>
      {status}
      {counts}
    </>
  );

  return (
    <>
      <div
        ref={ref}
        data-testid="scan-toolbar"
        // Above the phone's bottom bar, so the ⋯ menu opens over it on a short screen.
        className="sticky top-0 z-30 -mx-2 px-2 py-2 space-y-2 bg-gray-50 dark:bg-gray-900 flex-shrink-0"
      >
        <div className="flex items-center gap-2 md:gap-3">
          <ScanModeToggle />
          {isWide ? (
            <>
              <InventorySearchBar
                value={searchTerm}
                onChange={onSearchChange}
                placeholder="Search by ID..."
                className="flex-1 min-w-0"
              />
              <button
                type="button"
                onClick={onUploadCSV}
                disabled={isProcessingCSV}
                title="Reconcile with a CSV"
                className="h-[42px] inline-flex items-center gap-1.5 px-3 text-sm font-medium text-gray-700 dark:text-gray-200 bg-white dark:bg-gray-800 border border-gray-300 dark:border-gray-600 rounded-lg hover:bg-gray-50 dark:hover:bg-gray-700 flex-shrink-0 transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
              >
                <Upload className="h-4 w-4" />
                <span className={isLarge ? '' : 'sr-only'}>Reconcile</span>
              </button>
              <ShareButton onFormatSelect={onShareFormatSelect} disabled={!hasItems} iconOnly={!isLarge} />
              {!isCamera && <StartStopButton readerState={readerState} />}
              <SaveButton onSave={onSave} disabled={isSaveDisabled} isSaving={isSaving} count={saveableCount} title={saveTitle} />
            </>
          ) : (
            <>
              <div className="flex-1" />
              <button
                onClick={() => {
                  if (showPhoneSearch) onSearchChange('');
                  setSearchOpen(!showPhoneSearch);
                }}
                aria-label="Search"
                aria-pressed={showPhoneSearch}
                className={`h-9 w-9 rounded-lg border flex items-center justify-center flex-shrink-0 transition-colors ${
                  showPhoneSearch
                    ? 'border-blue-300 bg-blue-50 text-blue-700 dark:border-blue-700 dark:bg-blue-900/40 dark:text-blue-300'
                    : 'border-gray-300 bg-white text-gray-700 hover:bg-gray-50 dark:border-gray-600 dark:bg-gray-800 dark:text-gray-200 dark:hover:bg-gray-700'
                }`}
              >
                <Search className="w-4 h-4" />
              </button>
            </>
          )}
          <ScanMoreMenu
            onUploadCSV={onUploadCSV}
            isProcessingCSV={isProcessingCSV}
            onShareFormatSelect={onShareFormatSelect}
            hasItems={hasItems}
            onToggleAudio={onToggleAudio}
            isAudioEnabled={isAudioEnabled}
            onOpenSettings={onOpenSettings}
            onClearInventory={onClearInventory}
            showClearPulse={showClearPulse}
            onClearPulseEnd={onClearPulseEnd}
            includeReconcileAndShare={!isWide}
            // Phones page from the bottom bar, which has no room for a page size.
            pageSize={isWide ? undefined : pageSize}
            onPageSizeChange={setPageSize}
          />
        </div>
        {showPhoneSearch && (
          <InventorySearchBar value={searchTerm} onChange={onSearchChange} placeholder="Search by ID..." autoFocus={searchOpen} />
        )}
        {!isShort && below}
      </div>
      {isShort && below && <div className="space-y-2 flex-shrink-0">{below}</div>}
    </>
  );
}
