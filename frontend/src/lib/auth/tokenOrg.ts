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

/** Whether two tokens are for the same user in the same org. */
export function sameUserAndOrg(a: string, b: string): boolean {
  return claimsOf(a).user_id === claimsOf(b).user_id && orgIdOf(a) === orgIdOf(b);
}

function claimsOf(token: string): { user_id?: number; current_org_id?: number } {
  try {
    return jwtDecode(token);
  } catch {
    return {};
  }
}
