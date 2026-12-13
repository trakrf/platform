import { AlertTriangle } from 'lucide-react';
import type { NotificationRecipient } from '@/types/notifications';

const TEXT: Record<NonNullable<NotificationRecipient['email_blocked']>, string> = {
  bounced: 'Email bounced, check the address',
  complained: 'Marked alert email as spam',
};

/** Says why alert email to a contact's address is stopped; nothing when it is not. */
export function EmailBlockedNote({ blocked }: { blocked: NotificationRecipient['email_blocked'] }) {
  if (!blocked) return null;
  return (
    <span
      data-testid="email-blocked"
      className="inline-flex items-center gap-1 text-xs font-medium text-amber-700 dark:text-amber-400"
    >
      <AlertTriangle className="w-3.5 h-3.5 shrink-0" aria-hidden="true" />
      {TEXT[blocked]}
    </span>
  );
}
