import { ChevronLeft, ChevronRight } from 'lucide-react';
import { SaveButton, StartStopButton } from './ScanButtons';

interface ScanActionBarProps {
  showStart: boolean;
  /** "or pull the trigger" under the round button, when a reader is ready. */
  showTriggerHint: boolean;
  readerState: string;
  currentPage: number;
  totalPages: number;
  /** The rows that match the search and filters, across all pages. */
  totalItems: number;
  onPrevious: () => void;
  onNext: () => void;
  onSave: () => void;
  isSaveDisabled: boolean;
  isSaving: boolean;
  saveableCount: number;
  saveTitle: string;
}

/**
 * The phone's bottom bar, where a thumb reaches: a small pager on the left, the
 * big round Scan/Stop button in the middle and Save on the right.
 */
export function ScanActionBar({
  showStart,
  showTriggerHint,
  readerState,
  currentPage,
  totalPages,
  totalItems,
  onPrevious,
  onNext,
  onSave,
  isSaveDisabled,
  isSaving,
  saveableCount,
  saveTitle,
}: ScanActionBarProps) {
  const rowCount = `${totalItems} ${totalItems === 1 ? 'row' : 'rows'}`;
  const pagerButton = 'h-9 w-7 flex items-center justify-center text-gray-600 dark:text-gray-300 disabled:opacity-30';

  return (
    <div
      className={`sticky bottom-0 z-20 -mx-2 -mb-2 flex items-center gap-2 px-4 border-t border-gray-200 dark:border-gray-700 bg-white dark:bg-gray-800 ${
        // On a short screen the round button sits inside a lower bar, to leave the list room.
        showStart ? 'h-20 mt-8 short:h-14 short:mt-0' : 'h-16 short:h-14'
      }`}
    >
      {/* Also shown past the last page, which a shrinking filter can leave the list on. */}
      {totalPages > 1 || currentPage > 1 ? (
        // The count sits under the whole pager, not between the arrows, so a long
        // count cannot push Next under the round Scan button on a 320 px phone.
        <div className="flex flex-col items-center flex-shrink-0 leading-tight tabular-nums">
          <div className="flex items-center">
            <button onClick={onPrevious} disabled={currentPage <= 1} aria-label="Previous page" className={pagerButton}>
              <ChevronLeft className="w-4 h-4" />
            </button>
            <span className="text-sm text-gray-700 dark:text-gray-200">
              {currentPage}/{totalPages}
            </span>
            <button onClick={onNext} disabled={currentPage >= totalPages} aria-label="Next page" className={pagerButton}>
              <ChevronRight className="w-4 h-4" />
            </button>
          </div>
          <span className="-mt-1 text-[11px] text-gray-500 dark:text-gray-400 whitespace-nowrap">{rowCount}</span>
        </div>
      ) : (
        totalItems > 0 && <span className="text-xs text-gray-500 dark:text-gray-400 whitespace-nowrap">{rowCount}</span>
      )}
      {showStart && (
        <div className="absolute left-1/2 -translate-x-1/2 -top-8 short:top-1 flex flex-col items-center">
          <StartStopButton readerState={readerState} round />
          {showTriggerHint && (
            <span className="mt-0.5 text-[11px] text-gray-500 dark:text-gray-400 whitespace-nowrap short:hidden">or pull the trigger</span>
          )}
        </div>
      )}
      <div className="ml-auto">
        <SaveButton
          onSave={onSave}
          disabled={isSaveDisabled}
          isSaving={isSaving}
          count={saveableCount}
          title={saveTitle}
          large
        />
      </div>
    </div>
  );
}
