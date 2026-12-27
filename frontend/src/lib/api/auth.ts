import { apiClient } from './client';
import { TOKEN_TIMEOUT } from '@/lib/auth/tokenQueue';

export interface SignupRequest {
  email: string;
  password: string;
  org_name?: string;
  // TRA-971: contact details required for self-service signup (omitted for the
  // invitation flow, which joins an existing org).
  name?: string;
  phone?: string;
  website?: string;
  // TRA-970: deliberate opt-in to sign up on a non-prod (preview/demo) sandbox.
  acknowledge_non_prod?: boolean;
  invitation_token?: string;
}

export interface LoginRequest {
  email: string;
  password: string;
}

export interface User {
  id: number;
  email: string;
  name: string;
  created_at: string;
  updated_at: string;
  /**
   * TRA-1135: set on accounts an operator provisioned with a bootstrap
   * password. Optional because this record is persisted to localStorage —
   * a session that predates the field rehydrates without it, and an absent
   * value must read as "not gated" rather than throw.
   */
  must_change_password?: boolean;
}

export interface AuthResponse {
  data: {
    access_token: string;
    refresh_token: string;
    expires_in: number;
    user: User;
  };
}

export interface RefreshResponse {
  access_token: string;
  refresh_token: string;
  expires_in: number;
}

export interface ChangePasswordResponse extends RefreshResponse {
  message: string;
}

export interface MessageResponse {
  message: string;
}

export interface InvitationInfo {
  org_name: string;
  org_identifier: string;
  role: string;
  email: string;
  user_exists: boolean;
  inviter_name?: string;
}

export interface InvitationInfoResponse {
  data: InvitationInfo;
}

export const authApi = {
  signup: (data: SignupRequest) =>
    apiClient.post<AuthResponse>('/auth/signup', data),

  login: (data: LoginRequest) =>
    apiClient.post<AuthResponse>('/auth/login', data),

  forgotPassword: (email: string) =>
    apiClient.post<MessageResponse>('/auth/forgot-password', {
      email,
      reset_url: `${window.location.origin}/#reset-password`,
    }),

  resetPassword: (token: string, password: string) =>
    apiClient.post<MessageResponse>('/auth/reset-password', { token, password }),

  // Authenticated rotation (TRA-1130): re-proves the current password, unlike
  // the token-based reset above. It signs out every session, so callers must
  // store the returned token pair to stay signed in.
  changePassword: (currentPassword: string, newPassword: string) =>
    apiClient.put<ChangePasswordResponse>('/auth/password', {
      current_password: currentPassword,
      new_password: newPassword,
    }, TOKEN_TIMEOUT),

  getInvitationInfo: (token: string) =>
    apiClient.get<InvitationInfoResponse>(
      `/auth/invitation-info?token=${encodeURIComponent(token)}`
    ),

  // Longer than TOKEN_TIMEOUT: the server may already have spent the token, so
  // giving up on a slow answer loses the session.
  refresh: (refreshToken: string) =>
    apiClient.post<RefreshResponse>('/auth/refresh', { refresh_token: refreshToken }, { timeout: 60000 }),

  logout: (refreshToken: string) =>
    apiClient.post<MessageResponse>('/auth/logout', { refresh_token: refreshToken }, TOKEN_TIMEOUT),
};
