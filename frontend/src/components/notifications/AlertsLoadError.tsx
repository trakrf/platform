import { getServerErrorDetail } from '@/lib/api/errorMessage';

const BUTTON =
  'px-2.5 py-1 text-xs sm:text-sm font-medium rounded-lg border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-300 bg-white dark:bg-gray-800 hover:bg-gray-50 dark:hover:bg-gray-700 transition-colors disabled:opacity-50 disabled:cursor-not-allowed';

interface AlertsLoadErrorProps {
  error: unknown;
  retrying: boolean;
  onRetry: () => void;
  /** Pass on later pages only: the paging controls go when a page cannot load. */
  onFirstPage?: () => void;
}

export function AlertsLoadError({ error, retrying, onRetry, onFirstPage }: AlertsLoadErrorProps) {
  return (
    <div className="space-y-3">
      <p role="alert" className="text-sm text-red-600 dark:text-red-400">
        {getServerErrorDetail(error) ?? 'Failed to load alerts'}
      </p>
      <div className="flex gap-2">
        <button type="button" onClick={() => onRetry()} disabled={retrying} className={BUTTON}>
          {retrying ? 'Trying again…' : 'Try again'}
        </button>
        {onFirstPage && (
          <button type="button" onClick={onFirstPage} className={BUTTON}>
            Back to page 1
          </button>
        )}
      </div>
    </div>
  );
}
