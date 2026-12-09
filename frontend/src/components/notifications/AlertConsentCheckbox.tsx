import type { NotificationChannel } from '@/types/notifications';

const TERMS_URL = 'https://docs.trakrf.id/terms';
const PRIVACY_URL = 'https://docs.trakrf.id/privacy';
const LINK = 'text-blue-600 dark:text-blue-400 underline';

const EXPECT = 'They will get an alert when the asset changes location or triggers an alarm.';
const SMS_TERMS = 'Message and data rates may apply. Reply HELP for help or STOP to opt out';
const EMAIL_OPT_OUT = 'use the unsubscribe link at the end of every alert email';

type Wording = 'email' | 'sms' | 'both';

const COPY: Record<Wording, { label: string; alerts: string; terms: string }> = {
  email: {
    label: 'email',
    alerts: 'automated email alerts',
    terms: `${EXPECT} Message frequency varies. To opt out, they can ${EMAIL_OPT_OUT}.`,
  },
  sms: {
    label: 'SMS',
    alerts: 'recurring automated SMS alerts',
    terms: `Consent is not a condition of purchase. Message frequency varies. ${SMS_TERMS}.`,
  },
  both: {
    label: 'email and SMS',
    alerts: 'recurring automated email and SMS alerts',
    terms: `${EXPECT} Consent is not a condition of purchase. Message frequency varies. ${SMS_TERMS} of texts. To opt out of emails, they can ${EMAIL_OPT_OUT}.`,
  },
};

interface AlertConsentCheckboxProps {
  /** Prefix for element and test ids, as the form and the list can both show a box. */
  id: string;
  /** The channels ticked under "Send alerts by"; with none, the box is shown but inactive. */
  channels: NotificationChannel[];
  contactName: string;
  email: string;
  phone: string;
  assetName: string;
  checked: boolean;
  /** The form was submitted with a channel chosen and this box unticked. */
  showError: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}

/**
 * The operator's confirmation that a contact agreed to TrakRF alerts, worded
 * for exactly the channels chosen. Carrier and toll-free rules require SMS
 * consent to be an active choice with the program disclosures beside it, so the
 * parent never pre-ticks it. It is always shown, covering both channels until
 * one is chosen, so the terms are visible up front.
 */
export function AlertConsentCheckbox({
  id,
  channels,
  contactName,
  email,
  phone,
  assetName,
  checked,
  showError,
  disabled,
  onChange,
}: AlertConsentCheckboxProps) {
  const chosen = channels.length > 0;
  const wording: Wording = channels.length === 1 ? channels[0] : 'both';
  const { label, alerts, terms } = COPY[wording];
  const address = { email, sms: phone, both: `${email} and ${phone}` }[wording];
  const ticked = chosen && checked;
  return (
    <div
      data-testid={id}
      className={`p-3 border rounded-lg bg-white dark:bg-gray-800 ${
        showError ? 'border-red-500 dark:border-red-500' : 'border-gray-200 dark:border-gray-700'
      }`}
    >
      <label className="flex items-start gap-2 text-sm text-gray-700 dark:text-gray-300">
        <input
          type="checkbox"
          data-testid={`${id}-checkbox`}
          checked={ticked}
          disabled={disabled || !chosen}
          aria-invalid={showError}
          aria-describedby={`${id}-hint`}
          onChange={(e) => onChange(e.target.checked)}
          className="mt-0.5 h-4 w-4 shrink-0 text-blue-600 border-gray-300 dark:border-gray-600 rounded focus:ring-blue-500 disabled:opacity-50"
        />
        <span className="min-w-0 break-words">
          I confirm {contactName} has agreed to receive {alerts} from TrakRF about {assetName} at{' '}
          {address}. {terms} See the{' '}
          <a href={TERMS_URL} target="_blank" rel="noreferrer" className={LINK}>
            Terms and Conditions
          </a>{' '}
          and{' '}
          <a href={PRIVACY_URL} target="_blank" rel="noreferrer" className={LINK}>
            Privacy Policy
          </a>
          .
        </span>
      </label>
      {showError ? (
        <p
          id={`${id}-hint`}
          role="alert"
          data-testid={`${id}-error`}
          className="mt-1 ml-6 text-xs text-red-600 dark:text-red-400"
        >
          Confirm the contact agreed to {label} alerts to continue.
        </p>
      ) : (
        !ticked && (
          <p id={`${id}-hint`} className="mt-1 ml-6 text-xs text-gray-500 dark:text-gray-400">
            {chosen
              ? `Required for ${label} alerts. Do not continue if they have not agreed.`
              : 'Choose Email or SMS above; this confirmation is then required.'}
          </p>
        )
      )}
    </div>
  );
}
