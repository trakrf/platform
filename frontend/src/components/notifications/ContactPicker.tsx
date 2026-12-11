import type { NotificationRecipient } from '@/types/notifications';

interface ContactPickerProps {
  contacts: NotificationRecipient[];
  selectedId: number | null;
  disabled: boolean;
  /** Why a contact cannot be picked, e.g. "Already subscribed"; null when they can. */
  blockedReason: (contact: NotificationRecipient) => string | null;
  onSelect: (id: number) => void;
}

/**
 * Radio rows rather than a native list box: nothing looks picked until the user
 * picks, and long details wrap on narrow screens.
 */
export function ContactPicker({
  contacts,
  selectedId,
  disabled,
  blockedReason,
  onSelect,
}: ContactPickerProps) {
  return (
    <div
      role="radiogroup"
      aria-label="Choose a contact"
      data-testid="add-subscriber-contact-select"
      className="mt-2 max-h-48 overflow-y-auto border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 divide-y divide-gray-200 dark:divide-gray-700"
    >
      {contacts.map((r) => {
        const blocked = blockedReason(r);
        const rowClass = blocked
          ? 'cursor-not-allowed opacity-60'
          : r.id === selectedId
            ? 'cursor-pointer bg-blue-50 dark:bg-blue-900/20'
            : 'cursor-pointer hover:bg-gray-50 dark:hover:bg-gray-700/50';
        return (
          <label key={r.id} className={`flex items-start gap-3 px-3 py-2 ${rowClass}`}>
            <input
              type="radio"
              name="add-subscriber-contact"
              data-testid={`add-subscriber-contact-${r.id}`}
              value={r.id}
              checked={r.id === selectedId}
              disabled={disabled || blocked !== null}
              onChange={() => onSelect(r.id)}
              className="mt-1 h-4 w-4 text-blue-600 border-gray-300 dark:border-gray-600 focus:ring-blue-500"
            />
            <span className="flex-1 min-w-0">
              <span className="block text-sm font-medium text-gray-900 dark:text-gray-100">
                {r.name}
              </span>
              <span className="block text-xs text-gray-500 dark:text-gray-400 break-all">
                {[r.email, r.phone].filter(Boolean).join(' · ')}
              </span>
            </span>
            {blocked && (
              <span className="shrink-0 text-xs text-gray-600 dark:text-gray-300">{blocked}</span>
            )}
          </label>
        );
      })}
    </div>
  );
}
