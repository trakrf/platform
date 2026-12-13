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
 * be seen while the camera is off.
 */
export const REPEAT_WINDOW_MS = 1500;

export interface RepeatFilter {
  /** Returns true when the value is a new read, false when it is a repeat. */
  isNew: (value: string) => boolean;
  /** Stops the window. Does nothing if already paused. */
  pause: () => void;
  /** Continues the window where it stopped. Does nothing if not paused. */
  resume: () => void;
}

export function createRepeatFilter(windowMs: number = REPEAT_WINDOW_MS): RepeatFilter {
  const lastSeen = new Map<string, number>();
  let pausedAt: number | null = null;
  return {
    isNew: (value) => {
      const now = Date.now();
      for (const [seen, at] of lastSeen) {
        if (now - at >= windowMs) lastSeen.delete(seen);
      }
      const repeat = lastSeen.has(value);
      lastSeen.set(value, now);
      return !repeat;
    },
    pause: () => {
      pausedAt ??= Date.now();
    },
    resume: () => {
      if (pausedAt === null) return;
      const off = Date.now() - pausedAt;
      for (const [seen, at] of lastSeen) lastSeen.set(seen, at + off);
      pausedAt = null;
    },
  };
}
