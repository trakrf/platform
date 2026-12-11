import type { OrgMember } from '@/types/org';
import type { NotificationRecipient, NotificationSubscription } from '@/types/notifications';

/** Someone who can be subscribed: a saved contact, or an org member who is not one yet. */
export interface ContactChoice {
  key: string;
  /** Null for an org member: picking them creates the contact on subscribe. */
  recipientId: number | null;
  name: string;
  email?: string | null;
  phone?: string | null;
  /** The contact is switched off: listed so they can be found, but not pickable. */
  inactive?: boolean;
}

const byName = (a: ContactChoice, b: ContactChoice) => a.name.localeCompare(b.name);

/**
 * Active contacts first, then org members, then inactive contacts. A member whose
 * email already belongs to a contact is left out, even when that contact is
 * inactive: they are the same person, and the API refuses a second contact with
 * that address.
 */
export function contactChoices(
  recipients: NotificationRecipient[],
  members: OrgMember[]
): ContactChoice[] {
  const taken = new Set(recipients.flatMap((r) => (r.email ? [r.email.trim().toLowerCase()] : [])));
  const contacts = recipients.map(({ id, name, email, phone, is_active }) => ({
    key: String(id),
    recipientId: id,
    name,
    email,
    phone,
    inactive: !is_active,
  }));
  const others = members
    .filter((m) => m.email && !taken.has(m.email.trim().toLowerCase()))
    .map((m) => ({
      key: `member-${m.user_id}`,
      recipientId: null,
      name: m.name?.trim() || m.email,
      email: m.email,
    }));
  return [
    ...contacts.filter((c) => !c.inactive).sort(byName),
    ...others.sort(byName),
    ...contacts.filter((c) => c.inactive).sort(byName),
  ];
}

/**
 * Why someone cannot be added to an asset, or null when they can: their contact
 * is inactive, or every channel they have details for already has a subscription,
 * switched on or off.
 */
export function blockedReason(choice: ContactChoice, subscriptions: NotificationSubscription[]) {
  if (choice.inactive) return 'Contact inactive';
  const reachable = (['email', 'sms'] as const).filter((c) =>
    c === 'email' ? choice.email : choice.phone
  );
  const existing = subscriptions.filter(
    (s) => s.recipient_id === choice.recipientId && reachable.includes(s.channel)
  );
  if (existing.length === 0 || existing.length < reachable.length) return null;
  return existing.some((s) => s.is_active) ? 'Already subscribed' : 'Alerts off';
}
