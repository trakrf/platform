import { jwtDecode } from 'jwt-decode';

/**
 * The org a token is for, or null if it has none or is invalid.
 *
 * Kept out of orgContext.ts so the API client can use it: that file imports the
 * auth store, which imports the client.
 */
export function orgIdOf(token: string): number | null {
  return claimsOf(token).current_org_id || null; // 0 means none
}

/** Shown when a request or save was meant for a session that has been replaced. */
export const SESSION_CHANGED = 'Your account or organization changed meanwhile. Check the page and try again.';

/**
 * The same, for a change the server had already answered: trying again could make it
 * twice. The API client tells the user, so callers must not say that it failed.
 */
export const SENT_BEFORE_CHANGE =
  'This reached the server, but your account or organization changed meanwhile. Check whether it was saved before you try again.';

/** Whether the user or org changed under a save. Its remaining steps must not be sent. */
export const isSessionChange = (error: unknown): boolean =>
  wasSentBeforeChange(error) || (error instanceof Error && error.message === SESSION_CHANGED);

export const wasSentBeforeChange = (error: unknown): boolean =>
  error instanceof Error && error.message === SENT_BEFORE_CHANGE;

/** Whether two tokens are for the same user in the same org. */
export function sameUserAndOrg(a: string, b: string): boolean {
  return claimsOf(a).user_id === claimsOf(b).user_id && orgIdOf(a) === orgIdOf(b);
}

/** Whether a token has run out, by this device's clock. */
export function isExpired(token: string): boolean {
  const { exp } = claimsOf(token);
  return !!exp && exp * 1000 < Date.now();
}

function claimsOf(token: string): { exp?: number; user_id?: number; current_org_id?: number } {
  try {
    return jwtDecode(token) ?? {};
  } catch {
    return {};
  }
}
