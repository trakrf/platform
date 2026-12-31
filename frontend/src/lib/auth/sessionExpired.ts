import toast from 'react-hot-toast';
import { assetIdFromHash } from '@/lib/routing/assetLink';

/**
 * Tells someone shown as signed in that their session expired, and takes them
 * to the login page. One toast id, so requests failing together show it once.
 * An asset link they were on (`#assets?id=5`) is saved for `handleAuthRedirect`,
 * so logging back in reopens that asset.
 */
export function tellSessionExpired(): void {
  if (assetIdFromHash() !== null) {
    sessionStorage.setItem('redirectAfterLogin', window.location.hash.slice(1));
  }
  toast.error('Session expired. Please log in again.', { id: 'session-expired' });
  window.location.hash = '#login';
}
