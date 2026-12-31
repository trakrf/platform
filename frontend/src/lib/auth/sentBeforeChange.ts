import toast from 'react-hot-toast';
import { SENT_BEFORE_CHANGE } from './tokenOrg';

/**
 * A toast, because the page that sent the save may have been reloaded. One toast
 * id, so the API client and a form can both say it.
 */
export function tellSentBeforeChange(): void {
  toast.error(SENT_BEFORE_CHANGE, { id: 'sent-before-change', duration: 10000 });
}
