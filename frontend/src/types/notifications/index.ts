/**
 * Notification types: recipients (contacts), their per-asset subscriptions,
 * and the proposed alert-history contract.
 *
 * Recipient and subscription shapes mirror the backend JSON exactly. Optional
 * fields are omitted by the server when unset, never sent as null.
 */

/** Delivery channel for a subscription. */
export type NotificationChannel = 'email' | 'sms';

/** A contact that can receive asset notifications. Has an email, a phone, or both. */
export interface NotificationRecipient {
  id: number;
  org_id: number;
  name: string;
  email?: string;
  phone?: string;
  is_active: boolean;
  /** Assets with at least one active subscription for this contact. */
  subscribed_asset_count: number;
  /** Set while alert email to the current address is stopped after a bounce or spam complaint. */
  email_blocked?: 'bounced' | 'complained' | null;
  created_at: string;
  updated_at: string;
  deleted_at?: string;
}

export interface CreateNotificationRecipientRequest {
  name: string;
  email?: string;
  phone?: string;
  is_active?: boolean;
}

/**
 * Partial update: a set field replaces the stored value. Fields cannot be
 * cleared, so a recipient never loses its last contact method.
 */
export interface UpdateNotificationRecipientRequest {
  name?: string;
  email?: string;
  phone?: string;
  is_active?: boolean;
}

/** Links one recipient to one asset on one channel. Never deleted, only switched off. */
export interface NotificationSubscription {
  id: number;
  org_id: number;
  asset_id: number;
  recipient_id: number;
  channel: NotificationChannel;
  is_active: boolean;
  /**
   * The email address opted out of this asset's alerts, or all of the org's.
   * Only that person can undo it, so the API refuses to turn email back on.
   * Always false for SMS.
   */
  unsubscribed: boolean;
  created_at: string;
  updated_at: string;
}

/**
 * Subscribing is idempotent: an existing subscription is switched back on and
 * returned. Channel defaults to email on the server when omitted.
 */
export interface CreateNotificationSubscriptionRequest {
  recipient_id: number;
  channel?: NotificationChannel;
}

/** Change the channel or switch a subscription off (is_active: false) or back on. */
export interface UpdateNotificationSubscriptionRequest {
  channel?: NotificationChannel;
  is_active?: boolean;
}

/** Single-item envelope. */
export interface NotificationRecipientResponse {
  data: NotificationRecipient;
}

/** List envelope. Not paginated: the server returns the whole collection. */
export interface ListNotificationRecipientsResponse {
  data: NotificationRecipient[];
}

export interface NotificationSubscriptionResponse {
  data: NotificationSubscription;
}

/** List envelope. Not paginated: every subscription on the asset, active or not. */
export interface ListNotificationSubscriptionsResponse {
  data: NotificationSubscription[];
}

/*
 * Alert history — a proposed contract. No endpoint serves it yet; the UI runs
 * against generated data until the backend implements this exact shape.
 */

export type NotificationAlertType = 'alarm' | 'location_change';

/** not_delivered: the provider accepted the message, then reported it did not arrive. */
export type NotificationAlertStatus = 'sent' | 'not_delivered';

/** Why an accepted email did not arrive. */
export type NotDeliveredReason = 'bounced' | 'suppressed' | 'failed';

/** One notification sent to one recipient about one asset event. */
export interface NotificationAlert {
  /** Readable and unique, e.g. "alert-20261117T004422Z-alarm-2814749767106561". */
  id: string;
  asset_id: number;
  asset_name: string;
  asset_external_key: string;
  type: NotificationAlertType;
  /** When the event happened. */
  occurred_at: string;
  /** When the notification was sent. */
  sent_at: string;
  recipient_id: number;
  recipient_name: string;
  channel: NotificationChannel;
  /** Email only; null for SMS. */
  subject: string | null;
  /** The message as sent. */
  body: string;
  /**
   * Event specifics: an alarm has `location`; a location change has `to` and,
   * when known, `from`.
   */
  details: Record<string, string>;
  /** Absent means sent, for responses from before delivery status existed. */
  status?: NotificationAlertStatus;
  not_delivered_reason?: NotDeliveredReason | null;
  not_delivered_at?: string | null;
  /** When the recipient marked the email as spam. It did arrive, so status stays sent. */
  marked_as_spam_at?: string | null;
}

export interface NotificationAlertFilters {
  asset_id?: number;
  type?: NotificationAlertType;
  recipient_id?: number;
  channel?: NotificationChannel;
  status?: NotificationAlertStatus;
  /** Inclusive bounds on the sent time. A bare YYYY-MM-DD covers that local day. */
  from?: string;
  to?: string;
  page?: number;
  per_page?: number;
}

export interface ListNotificationAlertsResponse {
  data: NotificationAlert[];
  pagination: { total: number; page: number; per_page: number };
}

/*
 * In-app inbox: one entry per notification sent to the signed-in member.
 */

/** One inbox entry. viewed_at is null until the member opens it. */
export interface InboxItem {
  id: number;
  asset_id: number;
  asset_name: string;
  type: NotificationAlertType;
  title: string;
  body: string;
  /** ISO 8601, UTC. */
  sent_at: string;
  viewed_at: string | null;
}

export interface ListInboxParams {
  page?: number;
  /** Server default 20, max 100. */
  per_page?: number;
}

/** Newest first. unread_count covers the whole inbox, not just this page. */
export interface ListInboxResponse {
  data: InboxItem[];
  pagination: { total: number; page: number; per_page: number };
  unread_count: number;
}
