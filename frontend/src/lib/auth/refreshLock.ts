import { jwtDecode } from 'jwt-decode';

// Tabs share the stored session, but each keeps its own copy in memory. The
// server rotates the refresh token on every use and treats a second use as a
// replay, revoking the whole chain, so two tabs must never send the same one.

// Longer than the refresh request's own 15 s timeout, so a turn behind another
// tab's exchange is not given up while that exchange can still answer.
const LOCK_WAIT_MS = 20_000;

/**
 * Runs the refresh-token exchange under a lock every tab of the app shares.
 * Without Web Locks it just runs. If the lock cannot be had in time, or the
 * browser refuses it, the exchange counts as having had no answer: false, and
 * the session is kept.
 */
export async function withRefreshLock(run: () => Promise<boolean>): Promise<boolean> {
  const locks = typeof navigator === 'undefined' ? undefined : navigator.locks;
  if (!locks?.request) return run();
  // A timer, not AbortSignal.timeout: some browsers with Web Locks lack it.
  const waited = new AbortController();
  const timer = setTimeout(() => waited.abort(), LOCK_WAIT_MS);
  try {
    return await locks.request('trakrf-auth-refresh', { signal: waited.signal }, run);
  } catch (err) {
    console.warn('[AuthStore] Could not get the refresh lock; treating it as no answer:', err);
    return false;
  } finally {
    clearTimeout(timer);
  }
}

/** The stored session, as another tab may have left it. */
export function storedSession(): { token: string; refreshToken: string; userId: number | undefined } | null {
  try {
    const raw = localStorage.getItem('auth-storage');
    const state = raw ? JSON.parse(raw)?.state : null;
    if (typeof state?.token !== 'string' || typeof state?.refreshToken !== 'string') return null;
    return { token: state.token, refreshToken: state.refreshToken, userId: state.user?.id };
  } catch {
    return null;
  }
}

/**
 * The org an access token is scoped to, and when it expires. Access tokens all
 * live as long, so a later expiry means a newer token. Null when unreadable.
 */
export function tokenClaims(token: string | null): { orgId: number | null; exp: number | null } | null {
  if (!token) return null;
  try {
    const claims = jwtDecode<{ current_org_id?: number; exp?: number }>(token);
    return { orgId: claims.current_org_id || null, exp: claims.exp ?? null };
  } catch {
    return null;
  }
}

/**
 * The stored pair, when another tab of the same user, in the same org, holds a
 * newer one than `ours` (the claims of this tab's access token). Never an older
 * one: a tab with an old copy may have written it back, and that refresh token
 * is used. Never another org's: an org switch leaves this tab's own valid.
 * With no claims of its own, only while resuming and only a live pair.
 */
export function newerStoredPair(
  ownRefresh: string,
  ours: ReturnType<typeof tokenClaims>,
  userId: number | undefined,
  resuming: boolean
): { token: string; refreshToken: string } | null {
  const stored = storedSession();
  if (!stored || stored.refreshToken === ownRefresh || stored.userId !== userId) return null;
  const theirs = tokenClaims(stored.token);
  if (!theirs?.exp) return null;
  // No access token of its own to compare (it loaded while another tab was
  // resuming): that tab's pair, if still live. Only while resuming, which
  // loads the profile and its org after; a signed-in tab keeps its own.
  if (!ours) return resuming && theirs.exp > Date.now() / 1000 ? stored : null;
  if (theirs.orgId !== ours.orgId) return null;
  if (ours.exp && theirs.exp <= ours.exp) return null;
  return stored;
}
