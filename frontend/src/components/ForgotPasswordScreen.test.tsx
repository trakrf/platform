import '@testing-library/jest-dom';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import ForgotPasswordScreen from './ForgotPasswordScreen';
import { authApi } from '@/lib/api/auth';

vi.mock('@/lib/api/auth', () => ({
  authApi: { forgotPassword: vi.fn() },
}));

const submit = (email: string) => {
  fireEvent.change(screen.getByRole('textbox'), { target: { value: email } });
  fireEvent.submit(screen.getByRole('textbox').closest('form')!);
};

describe('ForgotPasswordScreen', () => {
  beforeEach(() => {
    vi.mocked(authApi.forgotPassword).mockReset();
  });
  afterEach(() => {
    cleanup();
  });

  it('shows "check your email" on success', async () => {
    vi.mocked(authApi.forgotPassword).mockResolvedValue({} as never);
    render(<ForgotPasswordScreen />);
    submit('a@example.com');
    expect(await screen.findByText('Check Your Email')).toBeInTheDocument();
  });

  it('still shows "check your email" on other errors, so nothing leaks', async () => {
    vi.mocked(authApi.forgotPassword).mockRejectedValue({ response: { status: 500 } });
    render(<ForgotPasswordScreen />);
    submit('a@example.com');
    expect(await screen.findByText('Check Your Email')).toBeInTheDocument();
  });

  it('shows the server detail on a 429 instead of claiming an email was sent', async () => {
    vi.mocked(authApi.forgotPassword).mockRejectedValue({
      response: {
        status: 429,
        data: { error: { type: 'rate_limited', detail: 'Too many attempts. Try again in 12 minutes.' } },
      },
    });
    render(<ForgotPasswordScreen />);
    submit('a@example.com');
    expect(await screen.findByText('Too many attempts. Try again in 12 minutes.')).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText('Check Your Email')).not.toBeInTheDocument());
  });

  it('falls back to a generic message on a 429 without a detail', async () => {
    vi.mocked(authApi.forgotPassword).mockRejectedValue({ response: { status: 429 } });
    render(<ForgotPasswordScreen />);
    submit('a@example.com');
    expect(await screen.findByText('Too many attempts. Please try again later.')).toBeInTheDocument();
  });
});
