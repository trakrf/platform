import toast from 'react-hot-toast';

/**
 * Tells someone shown as signed in that their session expired, and takes them
 * to the login page. One toast id, so requests failing together show it once.
 */
export function tellSessionExpired(): void {
  toast.error('Session expired. Please log in again.', { id: 'session-expired' });
  window.location.hash = '#login';
}
