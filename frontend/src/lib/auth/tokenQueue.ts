export const TOKEN_TIMEOUT = { timeout: 15000 };

let last: Promise<unknown> = Promise.resolve();

/**
 * Run work that gets a new token pair and stores it, one at a time, so the last
 * pair stored is the last one the server issued. `work` must not queue more, and
 * its requests need a timeout, or one that hangs blocks the next login.
 */
export function queueTokenWork<T>(work: () => Promise<T>): Promise<T> {
  const run = last.then(() => withTabLock(work));
  last = run.catch(() => {});
  return run;
}

let users = 0;
let held: Promise<(() => void) | null> | null = null;

/**
 * Run work while no other tab changes the tokens. Work in this tab shares the
 * lock, because an org switch may need a token refresh to finish.
 *
 * If a stuck tab keeps the lock, `unlocked` runs instead. By default that is the
 * work itself, so that a login never depends on another tab.
 *
 * shortcut: no lock where the browser has none (plain http), so two tabs there
 * can still spend one refresh token twice; serve the app over https to fix it.
 */
export async function withTabLock<T>(work: () => Promise<T>, unlocked = work): Promise<T> {
  users++;
  held ??= acquireTabLock();
  const release = await held;
  try {
    return await (release ? work() : unlocked());
  } finally {
    if (--users === 0) {
      held = null;
      release?.();
    }
  }
}

/** Resolves to the release function, or to null when the lock cannot be had. */
function acquireTabLock(): Promise<(() => void) | null> {
  return new Promise((acquired) => {
    if (!navigator.locks) return acquired(() => {});
    // Longer than any token request (a refresh may take 60 s). A tab that is stuck must not block the rest.
    const giveUp = new AbortController();
    const timer = setTimeout(() => giveUp.abort(), 90000);
    navigator.locks
      .request('trakrf-auth-refresh', { signal: giveUp.signal }, () => {
        clearTimeout(timer);
        return new Promise<void>((release) => acquired(release));
      })
      .catch(() => {
        clearTimeout(timer);
        acquired(null);
      });
  });
}
