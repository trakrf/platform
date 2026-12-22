/**
 * Drops repeat camera reads.
 *
 * A camera decodes the same label on every frame it is in view. A value is
 * accepted the first time it is seen, then ignored until it has been out of
 * view for `windowMs`. Every sighting pushes that window forward, so a label
 * held in view gives one read however long it stays there. A different value
 * is accepted at once.
 *
 * Time between `pause` and `resume` does not count as out of view: nothing can
 * be seen while the camera is off. A camera that has just restarted can also
 * take a few seconds to focus, so a label that was in view at the pause gets
 * the longer RESTART_WINDOW_MS to be seen again.
 */
export const REPEAT_WINDOW_MS = 1500;
export const RESTART_WINDOW_MS = 5000;

export interface RepeatFilter {
  /** Returns true when the value is a new read, false when it is a repeat. */
  isNew: (value: string) => boolean;
  /** Stops the window. Does nothing if already paused. */
  pause: () => void;
  /** Starts the restart window. Does nothing if not paused. */
  resume: () => void;
}

export function createRepeatFilter(windowMs: number = REPEAT_WINDOW_MS): RepeatFilter {
  const ignoreUntil = new Map<string, number>();
  let pausedAt: number | null = null;

  const dropExpired = (at: number) => {
    for (const [value, until] of ignoreUntil) {
      if (at >= until) ignoreUntil.delete(value);
    }
  };

  return {
    isNew: (value) => {
      const now = Date.now();
      dropExpired(now);
      const repeat = ignoreUntil.has(value);
      ignoreUntil.set(value, now + windowMs);
      return !repeat;
    },
    pause: () => {
      pausedAt ??= Date.now();
    },
    resume: () => {
      if (pausedAt === null) return;
      // A label that had already left before the pause is not held back.
      dropExpired(pausedAt);
      const until = Date.now() + RESTART_WINDOW_MS;
      for (const value of ignoreUntil.keys()) ignoreUntil.set(value, until);
      pausedAt = null;
    },
  };
}
