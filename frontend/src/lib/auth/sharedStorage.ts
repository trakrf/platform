/**
 * Storage for stores that know about other tabs. All tabs share one stored session
 * and one stored scan, but each has its own copy in memory. A tab must not write
 * its copy back unless it changed it, or it undoes what another tab stored.
 */
export const AUTH_STORAGE_KEY = 'auth-storage';

export interface StoredSession {
  token: string | null;
  refreshToken: string | null;
  user: unknown;
}

let lastStored: string | null = null; // the session in storage, as this tab last read or wrote it
let paused = false;

let storage: Storage | null = null;

/** For the auth store. Throws if the browser blocks storage; the session then stays in memory. */
export function sharedStorage() {
  storage = localStorage;
  return tabStorage((value) => (lastStored = value));
}

/** For any store. `onStored` hears what this tab reads from storage or writes to it. */
export function tabStorage(onStored: (value: string | null) => void = () => {}) {
  const own = localStorage;
  let lastOwn: string | null = null; // this tab's state, as of its last change
  return {
    getItem: (key: string) => {
      lastOwn = own.getItem(key);
      onStored(lastOwn);
      return lastOwn;
    },
    setItem: (key: string, value: string) => {
      if (value === lastOwn) return;
      if (!paused) {
        own.setItem(key, value); // throws when storage is full; the next change tries again
        onStored(value);
      }
      lastOwn = value;
    },
    removeItem: (key: string) => {
      own.removeItem(key);
      lastOwn = null;
      onStored(null);
    },
  };
}

/** Change stores in this tab only, leaving what the tabs share as it is. */
export function inThisTabOnly(change: () => void): void {
  paused = true;
  try {
    change();
  } finally {
    paused = false;
  }
}

/** True while this tab follows a change made in another one. */
export const isThisTabOnly = () => paused;

/** The stored session if another tab changed it since the last call, or null. */
export function takeOtherTabsChange(): StoredSession | null {
  if (!storage) return null;
  const raw = storage.getItem(AUTH_STORAGE_KEY);
  if (raw === lastStored) return null;
  lastStored = raw;
  try {
    const state = raw ? JSON.parse(raw).state : null;
    return { token: state?.token ?? null, refreshToken: state?.refreshToken ?? null, user: state?.user ?? null };
  } catch {
    return null;
  }
}
