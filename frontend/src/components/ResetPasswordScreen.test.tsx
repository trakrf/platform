import { describe, it, expect, vi, afterEach } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import '@testing-library/jest-dom';
import ResetPasswordScreen from './ResetPasswordScreen';
import { AxiosError } from 'axios';
import { authApi } from '@/lib/api/auth';
import { apiClient } from '@/lib/api/client';
import { useAuthStore } from '@/stores/authStore';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function submitWithError(detail: string) {
  vi.spyOn(authApi, 'resetPassword').mockRejectedValue({
    response: { status: 400, data: { error: { title: 'Bad request', detail } } },
  });
  submit();
}

function submit() {
  const { container } = render(<ResetPasswordScreen token="t" />);
  container.querySelectorAll('input').forEach((input) => {
    fireEvent.change(input, { target: { value: 'samepass123' } });
  });
  fireEvent.submit(container.querySelector('form')!);
}

describe('ResetPasswordScreen errors', () => {
  it('says why a password was refused and keeps the form', async () => {
    submitWithError('New password must be different from your current password');
    expect(await screen.findByText(/must be different/)).toBeInTheDocument();
    expect(screen.queryByText('Invalid or Expired Link')).not.toBeInTheDocument();
  });

  it('offers a new link when this one is no longer valid', async () => {
    submitWithError('Invalid or expired reset link');
    expect(await screen.findByText('Invalid or Expired Link')).toBeInTheDocument();
  });
});

describe('ResetPasswordScreen with a session open in this browser', () => {
  const pair = { access_token: 'new', refresh_token: 'new-refresh' };
  let calls: string[];

  const reset = async (refreshStatus: number) => {
    calls = [];
    apiClient.defaults.adapter = async (config) => {
      calls.push(config.url ?? '');
      const status = config.url === '/auth/refresh' ? refreshStatus : 200;
      const response = { status, statusText: '', data: pair, headers: {}, config };
      if (status >= 400) throw new AxiosError(`status ${status}`, 'ERR_BAD_RESPONSE', config, null, response);
      return response;
    };
    window.location.hash = '#reset-password';
    useAuthStore.setState({ token: 'old', refreshToken: 'old-refresh', isAuthenticated: true });
    submit();
    await waitFor(() => expect(window.location.hash).toBe('#login'));
    await waitFor(() => expect(calls).toContain('/auth/refresh'));
    await new Promise((r) => setTimeout(r, 20));
  };

  it('ends it when the reset did', async () => {
    await reset(401);
    expect(useAuthStore.getState()).toMatchObject({ token: null, refreshToken: null, isAuthenticated: false });
  });

  it('keeps it when the reset was for another account', async () => {
    await reset(200);
    expect(useAuthStore.getState()).toMatchObject({ token: 'new', refreshToken: 'new-refresh', isAuthenticated: true });
  });

  it('leaves a session alone whose access token ran out before the page opened', async () => {
    calls = [];
    apiClient.defaults.adapter = async (config) => {
      calls.push(config.url ?? '');
      return { status: 200, statusText: '', data: pair, headers: {}, config };
    };
    window.location.hash = '#reset-password';
    useAuthStore.setState({ token: null, refreshToken: 'old-refresh', user: null, isAuthenticated: false });
    submit();
    await waitFor(() => expect(window.location.hash).toBe('#login'));
    await new Promise((r) => setTimeout(r, 20));
    expect(calls).not.toContain('/auth/refresh');
    expect(useAuthStore.getState()).toMatchObject({ token: null, refreshToken: 'old-refresh' });
  });

  it('keeps it when the server could not say', async () => {
    await reset(500);
    expect(useAuthStore.getState()).toMatchObject({ token: 'old', refreshToken: 'old-refresh', isAuthenticated: true });
    expect(calls).not.toContain('/auth/logout');
  });
});
