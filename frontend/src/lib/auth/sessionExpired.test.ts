import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest';
import toast from 'react-hot-toast';
import { tellSessionExpired } from './sessionExpired';
import { handleAuthRedirect } from '@/utils/authRedirect';

describe('tellSessionExpired', () => {
  beforeEach(() => {
    sessionStorage.clear();
    window.location.hash = '';
    vi.spyOn(toast, 'error').mockImplementation(() => '');
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('takes the user to login and says the session expired', () => {
    window.location.hash = '#assets';
    tellSessionExpired();
    expect(window.location.hash).toBe('#login');
    expect(toast.error).toHaveBeenCalledWith('Session expired. Please log in again.', { id: 'session-expired' });
  });

  it('brings the user back to the asset link they were on after logging in', () => {
    window.location.hash = '#assets?id=5';
    tellSessionExpired();
    expect(sessionStorage.getItem('redirectAfterLogin')).toBe('assets?id=5');

    handleAuthRedirect();
    expect(window.location.hash).toBe('#assets?id=5');
  });

  it('saves nothing for a screen that is not an asset link', () => {
    window.location.hash = '#inventory';
    tellSessionExpired();
    expect(sessionStorage.getItem('redirectAfterLogin')).toBeNull();
  });

  it('keeps the saved link when requests failing together call it again', () => {
    window.location.hash = '#assets?id=5';
    tellSessionExpired();
    tellSessionExpired();
    expect(sessionStorage.getItem('redirectAfterLogin')).toBe('assets?id=5');
  });
});
