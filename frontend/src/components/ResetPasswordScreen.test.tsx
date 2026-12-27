import { describe, it, expect, vi, afterEach } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import '@testing-library/jest-dom';
import ResetPasswordScreen from './ResetPasswordScreen';
import { authApi } from '@/lib/api/auth';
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

it('ends the session still open in this browser', async () => {
  vi.spyOn(authApi, 'resetPassword').mockResolvedValue({} as never);
  vi.spyOn(authApi, 'logout').mockResolvedValue({} as never);
  useAuthStore.setState({ token: 'old', refreshToken: 'old-refresh', isAuthenticated: true });
  submit();
  await waitFor(() => expect(window.location.hash).toBe('#login'));
  expect(useAuthStore.getState()).toMatchObject({ token: null, refreshToken: null, isAuthenticated: false });
});
