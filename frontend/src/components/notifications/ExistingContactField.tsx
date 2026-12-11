import type { ContactChoice } from '@/lib/notifications/contactChoices';
import { ContactPicker } from './ContactPicker';

interface ExistingContactFieldProps {
  contacts: ContactChoice[];
  search: string;
  onSearch: (value: string) => void;
  selectedKey: string | null;
  disabled: boolean;
  blockedReason: (contact: ContactChoice) => string | null;
  onSelect: (key: string) => void;
  /** Shown instead of the list when there is nobody in it. */
  emptyText: string;
  membersFailed: boolean;
}

const NOTE = 'mt-1 text-sm text-gray-500 dark:text-gray-400';

/** Search and pick a saved contact or an org member. */
export function ExistingContactField({
  contacts,
  search,
  onSearch,
  selectedKey,
  disabled,
  blockedReason,
  onSelect,
  emptyText,
  membersFailed,
}: ExistingContactFieldProps) {
  return (
    <div>
      <label
        htmlFor="add-subscriber-contact-search"
        className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1"
      >
        Contact
      </label>
      <input
        id="add-subscriber-contact-search"
        data-testid="add-subscriber-contact-search"
        type="search"
        placeholder="Search by name, email or phone"
        value={search}
        disabled={disabled}
        onChange={(e) => onSearch(e.target.value)}
        className="block w-full px-3 py-2 border rounded-lg border-gray-300 dark:border-gray-600 focus:ring-blue-500 bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 disabled:opacity-50"
      />
      {contacts.length > 0 ? (
        <ContactPicker
          contacts={contacts}
          selectedKey={selectedKey}
          disabled={disabled}
          blockedReason={blockedReason}
          onSelect={onSelect}
        />
      ) : (
        <p className={NOTE}>{emptyText}</p>
      )}
      {membersFailed && (
        <p className={NOTE}>Org members could not be loaded, so only contacts are listed.</p>
      )}
    </div>
  );
}
