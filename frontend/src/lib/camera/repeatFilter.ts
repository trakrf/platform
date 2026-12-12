/**
 * Drops repeat camera reads.
 *
 * A camera decodes the same label on every frame it is in view. A value is
 * accepted the first time it is seen, then ignored until it has been out of
 * view for `windowMs`. Every sighting pushes that window forward, so a label
 * held in view gives one read however long it stays there. A different value
 * is accepted at once.
 */
export const REPEAT_WINDOW_MS = 1500;

/** Returns true when the value is a new read, false when it is a repeat. */
export type RepeatFilter = (value: string) => boolean;

export function createRepeatFilter(windowMs: number = REPEAT_WINDOW_MS): RepeatFilter {
  const lastSeen = new Map<string, number>();
  return (value) => {
    const now = Date.now();
    for (const [seen, at] of lastSeen) {
      if (now - at >= windowMs) lastSeen.delete(seen);
    }
    const repeat = lastSeen.has(value);
    lastSeen.set(value, now);
    return !repeat;
  };
}
