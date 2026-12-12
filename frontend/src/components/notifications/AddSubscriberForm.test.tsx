import '@testing-library/jest-dom';
import type { ReactNode } from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';
import toast from 'react-hot-toast';
import { AddSubscriberForm } from './AddSubscriberForm';
import type { OrgMember } from '@/types/org';
import type {
  NotificationChannel,
  NotificationRecipient,
  NotificationSubscription,
} from '@/types/notifications';

vi.mock('react-hot-toast', () => ({
  default: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() }),
  Toaster: () => null,
}));

vi.mock('@/components/entitlement', () => ({
  PaidGate: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

const create = vi.fn();
const subscribe = vi.fn();
const refetchRecipients = vi.fn();
const recipientsOptions = vi.fn();
const hookState = {
  recipients: [] as NotificationRecipient[],
  subscriptions: [] as NotificationSubscription[],
  subscriptionsLoading: false,
  members: [] as OrgMember[],
  membersLoading: false,
  membersError: null as Error | null,
  subscriptionsError: null as Error | null,
};
vi.mock('@/hooks/orgs/useOrgMembers', () => ({
  useOrgMembers: () => ({
    members: hookState.members,
    isLoading: hookState.membersLoading,
    error: hookState.membersError,
  }),
}));
vi.mock('@/hooks/notifications', () => ({
  useNotificationRecipients: (options: unknown) => {
    recipientsOptions(options);
    return {
      recipients: hookState.recipients,
      isLoading: false,
      error: null,
      refetch: refetchRecipients,
    };
  },
  useNotificationRecipientMutations: () => ({ create }),
  useAssetSubscriptions: () => ({
    subscriptions: hookState.subscriptions,
    isLoading: hookState.subscriptionsLoading,
    error: hookState.subscriptionsError,
  }),
  useAssetSubscriptionMutations: () => ({ subscribe }),
}));

const recipient = (
  id: number,
  name: string,
  details: Partial<NotificationRecipient> = {}
): NotificationRecipient => ({
  id,
  org_id: 7,
  name,
  is_active: true,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...details,
});

const sub = (id: number, recipientId: number, channel: NotificationChannel): NotificationSubscription => ({
  id,
  org_id: 7,
  asset_id: 5,
  recipient_id: recipientId,
  channel,
  is_active: true,
  unsubscribed: false,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
});

const apiError = (status: number, detail: string) => ({
  response: { status, data: { error: { detail } } },
});

const onDone = vi.fn();
const onCancel = vi.fn();

function renderForm() {
  return render(
    <AddSubscriberForm assetId={5} assetName="Forklift 3" onDone={onDone} onCancel={onCancel} />
  );
}

const checkbox = (channel: NotificationChannel) =>
  screen.getByTestId(`add-subscriber-channel-${channel}`) as HTMLInputElement;

const consent = () => screen.getByTestId('add-subscriber-consent-checkbox') as HTMLInputElement;
const consentBox = () => screen.getByTestId('add-subscriber-consent');
const submitButton = () => screen.getByTestId('add-subscriber-submit') as HTMLButtonElement;

describe('AddSubscriberForm', () => {
  beforeEach(() => {
    hookState.members = [];
    hookState.membersLoading = false;
    hookState.membersError = null;
    hookState.subscriptions = [];
    hookState.subscriptionsLoading = false;
    hookState.subscriptionsError = null;
    hookState.recipients = [
      recipient(1, 'Ana', { email: 'ana@example.com' }),
      recipient(2, 'Ben', { email: 'ben@example.com', phone: '+15551234567' }),
      recipient(3, 'Off Olga', { email: 'olga@example.com', is_active: false }),
    ];
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it('subscribes an existing contact by email', async () => {
    subscribe.mockResolvedValue({ succeeded: [sub(10, 1, 'email')], failed: [] });
    renderForm();

    expect(screen.getByTestId('add-subscriber-mode-existing')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByRole('option', { name: /Off Olga/ })).not.toBeInTheDocument();

    fireEvent.change(screen.getByTestId('add-subscriber-contact-search'), { target: { value: 'ana' } });
    fireEvent.click(screen.getByTestId('add-subscriber-contact-1'));
    expect(checkbox('email')).toBeChecked();
    fireEvent.click(consent());
    fireEvent.click(screen.getByTestId('add-subscriber-submit'));

    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(subscribe).toHaveBeenCalledWith({ recipientId: 1, channels: ['email'] });
    expect(toast.success).toHaveBeenCalledWith('Ana will get Email alerts for Forklift 3');
  });

  it('disables a channel the contact has no detail for', () => {
    renderForm();
    fireEvent.click(screen.getByTestId('add-subscriber-contact-1'));

    expect(checkbox('sms')).toBeDisabled();
    expect(checkbox('sms')).not.toBeChecked();
    expect(screen.getByText('No phone on file')).toBeInTheDocument();
    expect(checkbox('email')).toBeEnabled();
  });

  it('asks for the missing detail when adding a new contact', () => {
    renderForm();
    fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));

    expect(screen.getByText('Enter an email to use this')).toBeInTheDocument();
    expect(screen.getByText('Enter a phone number to use this')).toBeInTheDocument();
  });

  it('creates a new contact then subscribes by both channels with a normalized phone', async () => {
    create.mockResolvedValue(recipient(9, 'Cleo', { email: 'cleo@example.com', phone: '+15551234567' }));
    subscribe.mockResolvedValue({
      succeeded: [sub(11, 9, 'email'), sub(12, 9, 'sms')],
      failed: [],
    });
    renderForm();

    fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
    fireEvent.change(screen.getByTestId('add-subscriber-name'), { target: { value: ' Cleo ' } });
    fireEvent.change(screen.getByTestId('add-subscriber-email'), { target: { value: 'cleo@example.com' } });
    fireEvent.change(screen.getByTestId('add-subscriber-phone-code'), { target: { value: '+1' } });
    fireEvent.change(screen.getByTestId('add-subscriber-phone-number'), { target: { value: '(555) 123-4567' } });
    expect(checkbox('email')).toBeChecked();
    expect(checkbox('sms')).toBeChecked();
    fireEvent.click(consent());
    fireEvent.click(screen.getByTestId('add-subscriber-submit'));

    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(create).toHaveBeenCalledWith({
      name: 'Cleo',
      email: 'cleo@example.com',
      phone: '+15551234567',
    });
    expect(subscribe).toHaveBeenCalledWith({ recipientId: 9, channels: ['email', 'sms'] });
    expect(toast.success).toHaveBeenCalledWith('Cleo will get Email and SMS alerts for Forklift 3');
  });

  it('shows a 409 from contact create inline and does not subscribe', async () => {
    create.mockRejectedValue(apiError(409, 'email already in use'));
    renderForm();

    fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
    fireEvent.change(screen.getByTestId('add-subscriber-name'), { target: { value: 'Dup' } });
    fireEvent.change(screen.getByTestId('add-subscriber-email'), { target: { value: 'ana@example.com' } });
    fireEvent.click(consent());
    fireEvent.click(screen.getByTestId('add-subscriber-submit'));

    expect(await screen.findByText(/email already in use\./)).toBeInTheDocument();
    expect(screen.getByText(/pick them under "Existing contact"/)).toBeInTheDocument();
    expect(subscribe).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
  });

  it('keeps the contact on a partial failure and retries only the failed channel', async () => {
    create.mockResolvedValue(recipient(9, 'Cleo', { email: 'cleo@example.com', phone: '+15551234567' }));
    subscribe.mockResolvedValueOnce({
      succeeded: [sub(11, 9, 'email')],
      failed: [{ channel: 'sms', error: apiError(500, 'SMS provider unavailable') }],
    });
    renderForm();

    fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
    fireEvent.change(screen.getByTestId('add-subscriber-name'), { target: { value: 'Cleo' } });
    fireEvent.change(screen.getByTestId('add-subscriber-email'), { target: { value: 'cleo@example.com' } });
    fireEvent.change(screen.getByTestId('add-subscriber-phone-code'), { target: { value: '+1' } });
    fireEvent.change(screen.getByTestId('add-subscriber-phone-number'), { target: { value: '5551234567' } });
    fireEvent.click(consent());
    fireEvent.click(screen.getByTestId('add-subscriber-submit'));

    expect(await screen.findByText('SMS failed: SMS provider unavailable')).toBeInTheDocument();
    expect(screen.getByText('Cleo is subscribed by Email.')).toBeInTheDocument();
    expect(screen.queryByTestId('add-subscriber-submit')).not.toBeInTheDocument();
    expect(screen.getByTestId('add-subscriber-name')).toBeDisabled();
    expect(onDone).not.toHaveBeenCalled();

    subscribe.mockResolvedValueOnce({ succeeded: [sub(12, 9, 'sms')], failed: [] });
    fireEvent.click(screen.getByTestId('add-subscriber-retry'));

    await waitFor(() => expect(onDone).toHaveBeenCalled());
    expect(create).toHaveBeenCalledTimes(1);
    expect(subscribe).toHaveBeenLastCalledWith({ recipientId: 9, channels: ['sms'] });
    expect(toast.success).toHaveBeenCalledWith('Cleo will get Email and SMS alerts for Forklift 3');
  });

  it('says when the person unsubscribed and offers no retry for it', async () => {
    subscribe.mockResolvedValue({
      succeeded: [],
      failed: [{ channel: 'email', error: apiError(409, '') }],
    });
    renderForm();
    fireEvent.click(screen.getByTestId('add-subscriber-contact-1'));
    fireEvent.click(consent());
    fireEvent.click(submitButton());

    expect(
      await screen.findByText(
        'Email failed: This person unsubscribed from these alerts. Only they can turn them back on.'
      )
    ).toBeInTheDocument();
    expect(screen.queryByTestId('add-subscriber-retry')).not.toBeInTheDocument();
    expect(screen.queryByText(/retry to finish subscribing/)).not.toBeInTheDocument();
    expect(onDone).not.toHaveBeenCalled();
  });

  it('defaults to a new contact when the org has none', () => {
    hookState.recipients = [];
    renderForm();

    expect(screen.getByTestId('add-subscriber-mode-new')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByText(/has no contacts yet/)).toBeInTheDocument();
    expect(screen.getByTestId('add-subscriber-name')).toBeInTheDocument();
  });

  it('starts with no contact picked and the channels and Subscribe disabled', () => {
    renderForm();

    expect(screen.getByRole('radiogroup', { name: 'Choose a contact' })).toBeInTheDocument();
    expect(screen.getAllByRole('radio').every((r) => !(r as HTMLInputElement).checked)).toBe(true);
    expect(checkbox('email')).toBeDisabled();
    expect(checkbox('sms')).toBeDisabled();
    expect(screen.getByText('Choose a contact first')).toBeInTheDocument();
    expect(screen.queryByText('No email on file')).not.toBeInTheDocument();
    expect(screen.getByTestId('add-subscriber-submit')).toBeDisabled();

    fireEvent.click(screen.getByTestId('add-subscriber-contact-1'));
    expect(screen.queryByText('Choose a contact first')).not.toBeInTheDocument();
    fireEvent.click(consent());
    expect(screen.getByTestId('add-subscriber-submit')).toBeEnabled();
  });

  it('disables Subscribe when every channel is unticked', () => {
    renderForm();
    fireEvent.click(screen.getByTestId('add-subscriber-contact-1'));
    fireEvent.click(checkbox('email'));

    expect(screen.getByTestId('add-subscriber-submit')).toBeDisabled();
  });

  it('checks new-contact fields once they are left', () => {
    renderForm();
    fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
    fireEvent.blur(screen.getByTestId('add-subscriber-name'));
    expect(screen.getByText('Name is required')).toBeInTheDocument();

    fireEvent.change(screen.getByTestId('add-subscriber-email'), { target: { value: 'cleo@' } });
    fireEvent.blur(screen.getByTestId('add-subscriber-email'));
    expect(screen.getByText('Enter a valid email address')).toBeInTheDocument();

    fireEvent.change(screen.getByTestId('add-subscriber-phone-number'), { target: { value: '07911123456' } });
    fireEvent.blur(screen.getByTestId('add-subscriber-phone-number'), { relatedTarget: null });
    expect(screen.getByText('Enter the country code, e.g. +1')).toBeInTheDocument();
    expect(screen.getByText('Leave out the leading 0')).toBeInTheDocument();
  });

  it('blocks a new contact with invalid fields on submit', () => {
    renderForm();
    fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
    fireEvent.change(screen.getByTestId('add-subscriber-email'), { target: { value: 'cleo@' } });
    fireEvent.click(consent());
    fireEvent.click(screen.getByTestId('add-subscriber-submit'));

    expect(screen.getByText('Name is required')).toBeInTheDocument();
    expect(screen.getByText('Enter a valid email address')).toBeInTheDocument();
    expect(create).not.toHaveBeenCalled();
  });

  describe('org members', () => {
    const member = (id: number, name: string, email: string): OrgMember => ({
      user_id: id,
      name,
      email,
      role: 'operator',
      joined_at: '2026-01-01T00:00:00Z',
    });
    const pickMax = () => fireEvent.click(screen.getByTestId('add-subscriber-contact-member-70'));

    it('lists members who are not contacts yet, after the contacts', () => {
      hookState.members = [
        member(70, 'Abe Max', 'max@example.com'),
        member(71, 'Ana M', 'ANA@example.com'),
        member(72, 'Olga', 'olga@example.com'), // her contact is inactive
      ];
      renderForm();

      expect(screen.getAllByRole('radio').map((r) => (r as HTMLInputElement).value)).toEqual([
        '1',
        '2',
        'member-70',
        '3',
      ]);
      expect(screen.getAllByText('Org member')).toHaveLength(1);
      // Listed, so nobody thinks Olga has left the org, but not pickable.
      expect(screen.getByTestId('add-subscriber-contact-3')).toBeDisabled();
      expect(screen.getByText('Contact inactive')).toBeInTheDocument();
      expect(create).not.toHaveBeenCalled();
    });

    it('creates the contact and subscribes it only on submit, after consent', async () => {
      hookState.members = [member(70, 'Max', 'max@example.com')];
      create.mockResolvedValue(recipient(9, 'Max', { email: 'max@example.com' }));
      subscribe.mockResolvedValue({ succeeded: [sub(11, 9, 'email')], failed: [] });
      renderForm();
      pickMax();

      expect(checkbox('sms')).toBeDisabled();
      expect(submitButton()).toBeDisabled();
      expect(create).not.toHaveBeenCalled();

      fireEvent.click(consent());
      fireEvent.click(submitButton());
      await waitFor(() => expect(onDone).toHaveBeenCalled());
      expect(create).toHaveBeenCalledWith({ name: 'Max', email: 'max@example.com' });
      expect(subscribe).toHaveBeenCalledWith({ recipientId: 9, channels: ['email'] });
    });

    it('asks for fresh contacts each time the form opens', () => {
      renderForm();
      expect(recipientsOptions).toHaveBeenCalledWith({ refetchOnMount: 'always' });
    });

    it('refreshes the list when someone else already made the member a contact', async () => {
      hookState.members = [member(70, 'Max', 'max@example.com')];
      create.mockRejectedValue(apiError(409, 'email already exists'));
      refetchRecipients.mockImplementation(async () => {
        hookState.recipients = [
          ...hookState.recipients,
          recipient(9, 'Max', { email: 'max@example.com' }),
        ];
      });
      renderForm();
      pickMax();
      fireEvent.click(consent());
      fireEvent.click(submitButton());

      expect(await screen.findByRole('alert')).toHaveTextContent(
        'Max is already a contact. Pick them again from the updated list.'
      );
      expect(screen.queryByText(/under "Existing contact"/)).not.toBeInTheDocument();
      expect(screen.queryByTestId('add-subscriber-contact-member-70')).not.toBeInTheDocument();
      expect(screen.getByTestId('add-subscriber-contact-9')).not.toBeChecked();
      expect(subscribe).not.toHaveBeenCalled();

      subscribe.mockResolvedValue({ succeeded: [sub(11, 9, 'email')], failed: [] });
      fireEvent.click(screen.getByTestId('add-subscriber-contact-9'));
      expect(screen.queryByRole('alert')).not.toBeInTheDocument();
      fireEvent.click(consent());
      fireEvent.click(submitButton());
      await waitFor(() => expect(onDone).toHaveBeenCalled());
      expect(subscribe).toHaveBeenCalledWith({ recipientId: 9, channels: ['email'] });
    });

    it('keeps the choice on screen between creating the contact and subscribing it', async () => {
      hookState.members = [member(70, 'Max', 'max@example.com')];
      create.mockResolvedValue(recipient(9, 'Max', { email: 'max@example.com' }));
      let finish: (value: unknown) => void = () => {};
      subscribe.mockReturnValue(new Promise((resolve) => (finish = resolve)));
      renderForm();
      pickMax();
      fireEvent.click(consent());
      fireEvent.click(submitButton());
      await waitFor(() => expect(subscribe).toHaveBeenCalled());

      expect(checkbox('email')).toBeChecked();
      expect(screen.queryByText('Choose a contact first')).not.toBeInTheDocument();
      finish({ succeeded: [sub(11, 9, 'email')], failed: [] });
      await waitFor(() => expect(onDone).toHaveBeenCalled());
    });

    it('lists contacts while the members are still loading', () => {
      hookState.membersLoading = true;
      renderForm();
      expect(screen.getByTestId('add-subscriber-contact-1')).toBeEnabled();
    });

    it('says when the members could not be loaded', () => {
      hookState.membersError = new Error('boom');
      renderForm();
      expect(screen.getByTestId('add-subscriber-contact-1')).toBeEnabled();
      expect(screen.getByText(/Org members could not be loaded/)).toBeInTheDocument();
    });

    it('does not create the contact again when only the subscribe step is retried', async () => {
      hookState.members = [member(70, 'Max', 'max@example.com')];
      create.mockResolvedValue(recipient(9, 'Max', { email: 'max@example.com' }));
      subscribe.mockResolvedValueOnce({
        succeeded: [],
        failed: [{ channel: 'email', error: apiError(500, 'down') }],
      });
      renderForm();
      pickMax();
      fireEvent.click(consent());
      fireEvent.click(submitButton());

      subscribe.mockResolvedValueOnce({ succeeded: [sub(11, 9, 'email')], failed: [] });
      fireEvent.click(await screen.findByTestId('add-subscriber-retry'));
      await waitFor(() => expect(onDone).toHaveBeenCalled());
      expect(create).toHaveBeenCalledTimes(1);
    });
  });

  describe('existing subscribers', () => {
    const radio = (id: number) => screen.getByTestId(`add-subscriber-contact-${id}`);
    const off = (id: number, recipientId: number, channel: NotificationChannel) => ({
      ...sub(id, recipientId, channel),
      is_active: false,
    });

    it('cannot pick someone subscribed on every channel they have', () => {
      hookState.subscriptions = [sub(10, 1, 'email'), sub(11, 2, 'email'), sub(12, 2, 'sms')];
      renderForm();

      expect(radio(1)).toBeDisabled();
      expect(radio(2)).toBeDisabled();
      expect(screen.getAllByText('Already subscribed')).toHaveLength(2);
    });

    it('offers only the channel they are not on yet', async () => {
      hookState.subscriptions = [sub(11, 2, 'email')];
      subscribe.mockResolvedValue({ succeeded: [sub(12, 2, 'sms')], failed: [] });
      renderForm();
      fireEvent.click(radio(2));

      expect(checkbox('email')).toBeDisabled();
      expect(checkbox('email')).not.toBeChecked();
      expect(screen.getByText('Already subscribed')).toBeInTheDocument();
      expect(consentBox()).toHaveTextContent('recurring automated SMS alerts');

      fireEvent.click(consent());
      fireEvent.click(submitButton());
      await waitFor(() => expect(onDone).toHaveBeenCalled());
      expect(subscribe).toHaveBeenCalledWith({ recipientId: 2, channels: ['sms'] });
    });

    it('does not turn switched-off alerts back on', () => {
      hookState.subscriptions = [off(10, 1, 'email'), off(11, 2, 'email')];
      renderForm();

      expect(radio(1)).toBeDisabled();
      expect(screen.getByText('Alerts off')).toBeInTheDocument();

      fireEvent.click(radio(2));
      expect(checkbox('email')).toBeDisabled();
      expect(checkbox('sms')).toBeChecked();
      expect(screen.getByText(/Turn them back on in the list below/)).toBeInTheDocument();
    });

    it('offers no one until the current subscribers are known', () => {
      hookState.subscriptionsLoading = true;
      const { unmount } = renderForm();
      expect(screen.queryByRole('radio')).not.toBeInTheDocument();
      expect(screen.getByText('Loading contacts…')).toBeInTheDocument();
      unmount();

      hookState.subscriptionsLoading = false;
      hookState.subscriptionsError = new Error('down');
      renderForm();
      expect(screen.queryByRole('radio')).not.toBeInTheDocument();
      expect(screen.getByText(/Could not load who is already subscribed/)).toBeInTheDocument();
    });
  });

  describe('consent', () => {
    const pickAna = () => fireEvent.click(screen.getByTestId('add-subscriber-contact-1'));
    const pickBen = () => fireEvent.click(screen.getByTestId('add-subscriber-contact-2'));
    const type = (field: string, value: string) =>
      fireEvent.change(screen.getByTestId(`add-subscriber-${field}`), { target: { value } });
    const submitForm = () => fireEvent.submit(screen.getByTestId('add-subscriber-form'));

    it('names only email when only email is chosen', () => {
      renderForm();
      pickAna();

      expect(consent()).not.toBeChecked();
      expect(consentBox()).toHaveTextContent(
        'I confirm Ana has agreed to receive automated email alerts from TrakRF about Forklift 3 at ana@example.com.'
      );
      expect(consentBox()).toHaveTextContent('when the asset changes location or triggers an alarm');
      expect(consentBox()).toHaveTextContent('To opt out, they can use the unsubscribe link at the end of every alert email.');
      expect(consentBox()).not.toHaveTextContent(/SMS|STOP|data rates/);
    });

    it('names only SMS, with the carrier disclosures, when only SMS is chosen', () => {
      renderForm();
      pickBen();
      fireEvent.click(checkbox('email'));

      expect(consentBox()).toHaveTextContent(
        'I confirm Ben has agreed to receive recurring automated SMS alerts from TrakRF about Forklift 3 at +15551234567.'
      );
      expect(consentBox()).toHaveTextContent(
        'Consent is not a condition of purchase. Message frequency varies. Message and data rates may apply. Reply HELP for help or STOP to opt out.'
      );
      expect(consentBox()).not.toHaveTextContent(/email/i);
    });

    it('covers email and SMS in one box when both are chosen', () => {
      renderForm();
      pickBen();

      expect(screen.getAllByTestId('add-subscriber-consent-checkbox')).toHaveLength(1);
      expect(consentBox()).toHaveTextContent(
        'I confirm Ben has agreed to receive recurring automated email and SMS alerts from TrakRF about Forklift 3 at ben@example.com and +15551234567.'
      );
      expect(consentBox()).toHaveTextContent('Message and data rates may apply.');
      expect(consentBox()).toHaveTextContent('Reply HELP for help or STOP to opt out of texts.');
      expect(consentBox()).toHaveTextContent('To opt out of emails, they can use the unsubscribe link at the end of every alert email.');
    });

    it('links the terms and the privacy policy', () => {
      renderForm();

      expect(screen.getByRole('link', { name: 'Terms and Conditions' })).toHaveAttribute(
        'href',
        'https://docs.trakrf.id/terms'
      );
      expect(screen.getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute(
        'href',
        'https://docs.trakrf.id/privacy'
      );
    });

    it('is shown but inactive until a channel is chosen', () => {
      renderForm();
      expect(consentBox()).toHaveTextContent('I confirm this contact has agreed');
      expect(consentBox()).toHaveTextContent('email and SMS alerts');
      expect(consent()).toBeDisabled();

      pickAna();
      expect(consent()).toBeEnabled();
      fireEvent.click(checkbox('email'));
      expect(consent()).toBeDisabled();
      expect(screen.getByText(/Choose Email or SMS above/)).toBeInTheDocument();
    });

    it('blocks Subscribe until ticked, then subscribes both channels', async () => {
      subscribe.mockResolvedValue({ succeeded: [sub(11, 2, 'email'), sub(12, 2, 'sms')], failed: [] });
      renderForm();
      pickBen();
      expect(submitButton()).toBeDisabled();

      fireEvent.click(consent());
      expect(submitButton()).toBeEnabled();
      fireEvent.click(submitButton());
      await waitFor(() => expect(onDone).toHaveBeenCalled());
      expect(subscribe).toHaveBeenCalledWith({ recipientId: 2, channels: ['email', 'sms'] });
    });

    it('shows an error, and sends nothing, when submitted directly without consent', () => {
      renderForm();
      pickBen();
      submitForm();

      expect(subscribe).not.toHaveBeenCalled();
      expect(screen.getByTestId('add-subscriber-consent-error')).toHaveTextContent(
        'Confirm the contact agreed to email and SMS alerts to continue.'
      );
      expect(consent()).toHaveAttribute('aria-invalid', 'true');

      fireEvent.click(consent());
      expect(screen.queryByTestId('add-subscriber-consent-error')).not.toBeInTheDocument();
      expect(consent()).toHaveAttribute('aria-invalid', 'false');
    });

    it('does not create a new contact when submitted without consent', () => {
      renderForm();
      fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
      type('name', 'Dee');
      type('email', 'dee@example.com');
      submitForm();

      expect(create).not.toHaveBeenCalled();
      expect(subscribe).not.toHaveBeenCalled();
    });

    it('clears when a channel is unticked or ticked', () => {
      renderForm();
      pickBen();
      fireEvent.click(consent());
      fireEvent.click(checkbox('sms'));
      expect(consent()).not.toBeChecked();

      fireEvent.click(consent());
      fireEvent.click(checkbox('sms'));
      expect(consent()).not.toBeChecked();
    });

    it('clears when a different contact is picked', () => {
      renderForm();
      pickAna();
      fireEvent.click(consent());
      pickBen();

      expect(consent()).not.toBeChecked();
      expect(consentBox()).toHaveTextContent('I confirm Ben has agreed');
    });

    it('follows the details typed for a new contact and clears when they change', () => {
      renderForm();
      fireEvent.click(screen.getByTestId('add-subscriber-mode-new'));
      type('name', 'Dee');
      type('email', 'dee@example.com');
      expect(consentBox()).toHaveTextContent('automated email alerts from TrakRF about Forklift 3 at dee@example.com.');
      fireEvent.click(consent());

      type('phone-number', '5551112222');
      expect(consent()).not.toBeChecked();
      expect(consentBox()).toHaveTextContent('at dee@example.com and the number provided.');
      type('phone-code', '+1');
      expect(consentBox()).toHaveTextContent('at dee@example.com and +15551112222.');

      fireEvent.click(consent());
      type('email', 'dan@example.com');
      expect(consent()).not.toBeChecked();
    });
  });
});
