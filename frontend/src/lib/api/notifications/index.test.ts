import { describe, it, expect, vi, beforeEach } from 'vitest';
import { notificationsApi } from './index';
import { apiClient } from '../client';

vi.mock('../client', () => ({
  apiClient: {
    get: vi.fn(),
    post: vi.fn(),
    patch: vi.fn(),
    delete: vi.fn(),
  },
}));

const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } };

describe('notificationsApi', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(apiClient.get).mockResolvedValue({ data: { data: [] } } as never);
    vi.mocked(apiClient.post).mockResolvedValue({
      data: { data: { id: 1 } },
    } as never);
    vi.mocked(apiClient.patch).mockResolvedValue({
      data: { data: { id: 1 } },
    } as never);
    vi.mocked(apiClient.delete).mockResolvedValue({ data: undefined } as never);
  });

  describe('recipients', () => {
    it('lists recipients without query params', async () => {
      await notificationsApi.listRecipients();
      expect(apiClient.get).toHaveBeenCalledWith('/notification-recipients');
    });

    it('gets one recipient by id', async () => {
      await notificationsApi.getRecipient(5);
      expect(apiClient.get).toHaveBeenCalledWith('/notification-recipients/5');
    });

    it('posts the create body through', async () => {
      const body = {
        name: 'Ana',
        email: 'ana@example.com',
        phone: '+256700000000',
      };
      await notificationsApi.createRecipient(body);
      expect(apiClient.post).toHaveBeenCalledWith('/notification-recipients', body);
    });

    it('patches with an explicit JSON content type', async () => {
      await notificationsApi.updateRecipient(5, { is_active: false });
      expect(apiClient.patch).toHaveBeenCalledWith(
        '/notification-recipients/5',
        { is_active: false },
        JSON_HEADERS
      );
    });

    it('deletes by id', async () => {
      await notificationsApi.deleteRecipient(5);
      expect(apiClient.delete).toHaveBeenCalledWith('/notification-recipients/5');
    });
  });

  describe('alerts', () => {
    it('lists alerts with the query as params', async () => {
      const query = { page: 2, per_page: 10, type: 'alarm' as const };
      await notificationsApi.listAlerts(query);
      expect(apiClient.get).toHaveBeenCalledWith('/notification-alerts', {
        params: query,
      });
    });
  });

  describe('asset subscriptions', () => {
    it('lists subscriptions under the asset', async () => {
      await notificationsApi.listAssetSubscriptions(12);
      expect(apiClient.get).toHaveBeenCalledWith('/assets/12/notification-subscriptions');
    });

    it('posts the subscribe body under the asset', async () => {
      await notificationsApi.subscribe(12, { recipient_id: 5, channel: 'sms' });
      expect(apiClient.post).toHaveBeenCalledWith('/assets/12/notification-subscriptions', {
        recipient_id: 5,
        channel: 'sms',
      });
    });

    it('patches one subscription with an explicit JSON content type', async () => {
      await notificationsApi.updateSubscription(12, 34, {
        channel: 'email',
        is_active: true,
      });
      expect(apiClient.patch).toHaveBeenCalledWith(
        '/assets/12/notification-subscriptions/34',
        { channel: 'email', is_active: true },
        JSON_HEADERS
      );
    });
  });

  describe('inbox', () => {
    it('lists the inbox with page params', async () => {
      await notificationsApi.listInbox({ page: 2, per_page: 50 });
      expect(apiClient.get).toHaveBeenCalledWith('/notification-inbox', {
        params: { page: 2, per_page: 50 },
      });
    });

    it('lists the inbox with no params by default', async () => {
      await notificationsApi.listInbox();
      expect(apiClient.get).toHaveBeenCalledWith('/notification-inbox', { params: {} });
    });

    it('returns the inbox page and unread count unchanged', async () => {
      const response = {
        data: {
          data: [
            {
              id: 7,
              asset_id: 3,
              asset_name: 'Forklift 3',
              type: 'alarm',
              title: 'Alarm',
              body: 'Forklift 3 left the yard',
              sent_at: '2026-12-01T10:00:00Z',
              viewed_at: null,
            },
          ],
          pagination: { page: 1, per_page: 20, total: 1 },
          unread_count: 1,
        },
      };
      vi.mocked(apiClient.get).mockResolvedValue(response as never);
      await expect(notificationsApi.listInbox()).resolves.toBe(response);
    });

    it('posts to view one entry', async () => {
      await notificationsApi.viewInboxItem(7);
      expect(apiClient.post).toHaveBeenCalledWith('/notification-inbox/7/view', {});
    });

    it('posts to view every entry', async () => {
      await notificationsApi.viewAllInbox();
      expect(apiClient.post).toHaveBeenCalledWith('/notification-inbox/view-all', {});
    });

    it('returns the view responses unchanged', async () => {
      const response = { status: 204, data: '' };
      vi.mocked(apiClient.post).mockResolvedValue(response as never);
      await expect(notificationsApi.viewInboxItem(7)).resolves.toBe(response);
      await expect(notificationsApi.viewAllInbox()).resolves.toBe(response);
    });
  });

  it('returns the axios response unchanged', async () => {
    const response = { data: { data: [{ id: 1, name: 'Ana' }] } };
    vi.mocked(apiClient.get).mockResolvedValue(response as never);
    await expect(notificationsApi.listRecipients()).resolves.toBe(response);
  });
});
