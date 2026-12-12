import type { ReactNode } from 'react';
import { X } from 'lucide-react';

interface NotificationsDialogProps {
  subtitle?: string;
  /** Omit when there is nothing behind the dialog to go back to. */
  onClose?: () => void;
  testId: string;
  /** Another dialog is open on top, so assistive tech must be able to leave this one. */
  covered?: boolean;
  children: ReactNode;
}

/**
 * The frame around notification settings. z-[60] so it can stack above
 * AssetDetailsModal (z-50). Full-screen below `sm`.
 */
export function NotificationsDialog({
  subtitle,
  onClose,
  testId,
  covered = false,
  children,
}: NotificationsDialogProps) {
  return (
    <>
      <div
        className="fixed inset-0 bg-black/50 z-[60] animate-fadeIn"
        onClick={onClose}
        aria-hidden="true"
      />
      <div className="fixed inset-0 z-[60] flex items-center justify-center p-0 sm:p-4">
        <div
          role="dialog"
          aria-modal={covered ? undefined : true}
          aria-labelledby="notifications-dialog-title"
          data-testid={testId}
          className="bg-white dark:bg-gray-800 shadow-2xl w-full h-full rounded-none sm:h-auto sm:max-w-2xl sm:max-h-[90vh] sm:rounded-lg overflow-hidden flex flex-col animate-slideUp"
          onClick={(e) => e.stopPropagation()}
        >
          <div className="flex items-center justify-between gap-3 px-4 sm:px-6 py-4 border-b border-gray-200 dark:border-gray-700">
            <div className="min-w-0">
              <h2
                id="notifications-dialog-title"
                className="text-xl font-bold text-gray-900 dark:text-gray-100"
              >
                Notifications
              </h2>
              {subtitle && (
                <p className="text-sm text-gray-600 dark:text-gray-400 truncate">{subtitle}</p>
              )}
            </div>
            {onClose && (
              <button
                type="button"
                onClick={onClose}
                className="p-2 hover:bg-gray-100 dark:hover:bg-gray-700 rounded-lg transition-colors"
                aria-label="Close modal"
              >
                <X className="w-5 h-5 text-gray-500 dark:text-gray-400" />
              </button>
            )}
          </div>

          <div className="flex-1 px-4 sm:px-6 py-4 overflow-y-auto">{children}</div>

          {onClose && (
            <div className="flex justify-end gap-3 px-4 sm:px-6 py-4 border-t border-gray-200 dark:border-gray-700">
              <button
                type="button"
                onClick={onClose}
                className="px-4 py-2 bg-gray-200 dark:bg-gray-700 text-gray-900 dark:text-gray-100 rounded-lg hover:bg-gray-300 dark:hover:bg-gray-600 font-medium transition-colors"
              >
                Close
              </button>
            </div>
          )}
        </div>
      </div>
    </>
  );
}
