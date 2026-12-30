import { useIsRecent } from '@/hooks/inventory/useIsRecent';

/** How long a tag reads as "New" after it first appears in the list. */
const NEW_FOR_MS = 3000;

/** Marks a tag that has just appeared in the list, so it is easy to spot mid-scan. */
export function NewTagBadge({ firstSeenTime }: { firstSeenTime?: number }) {
  const isNew = useIsRecent(firstSeenTime, NEW_FOR_MS);
  if (!isNew) return null;
  return (
    <span className="inline-flex items-center px-2 py-0.5 rounded-full text-[10px] sm:text-xs font-medium bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300 whitespace-nowrap">
      New
    </span>
  );
}
