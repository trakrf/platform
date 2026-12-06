import { apiClient } from './client';

export type UnsubscribeScope = 'asset' | 'organization';

export interface UnsubscribeState {
  /** Masked, such as o***@example.com. */
  email: string;
  asset_name: string;
  organization_name: string;
  asset_unsubscribed: boolean;
  organization_unsubscribed: boolean;
}

/** No login: the signed token from the email says whose alerts these are. */
export const unsubscribeApi = {
  get: (token: string) =>
    apiClient.get<{ data: UnsubscribeState }>('/notifications/unsubscribe', { params: { token } }),
  set: (token: string, scope: UnsubscribeScope, unsubscribed: boolean) =>
    apiClient.post<{ data: UnsubscribeState }>('/notifications/unsubscribe', {
      token,
      scope,
      unsubscribed,
    }),
};
