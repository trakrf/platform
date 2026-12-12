import axios from 'axios';
import { API_BASE_URL } from './client';

export type UnsubscribeScope = 'asset' | 'organization';

export interface UnsubscribeState {
  /** Masked, such as o***@example.com. */
  email: string;
  asset_name: string;
  organization_name: string;
  asset_unsubscribed: boolean;
  organization_unsubscribed: boolean;
}

// Not apiClient: that sends the signed-in user's token, and an expired one would
// take them to the login page instead.
const publicClient = axios.create({ baseURL: API_BASE_URL });

/**
 * No login: the signed token from the email says whose alerts these are. It
 * goes in the body, never the URL, because access logs keep URLs.
 */
export const unsubscribeApi = {
  get: (token: string) =>
    publicClient.post<{ data: UnsubscribeState }>('/notifications/unsubscribe/state', { token }),
  set: (token: string, scope: UnsubscribeScope, unsubscribed: boolean) =>
    publicClient.post<{ data: UnsubscribeState }>('/notifications/unsubscribe', {
      token,
      scope,
      unsubscribed,
    }),
};
