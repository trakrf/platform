export const TOKEN_TIMEOUT = { timeout: 15000 };

let last: Promise<unknown> = Promise.resolve();

/**
 * Run work that gets a new token pair and stores it, one at a time, so the last
 * pair stored is the last one the server issued. `work` must not queue more, and
 * its requests need a timeout, or one that hangs blocks the next login.
 */
export function queueTokenWork<T>(work: () => Promise<T>): Promise<T> {
  const run = last.then(work);
  last = run.catch(() => {});
  return run;
}
