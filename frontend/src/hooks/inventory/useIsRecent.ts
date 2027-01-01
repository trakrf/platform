import { useEffect, useState } from 'react';

/**
 * Whether `time` is within the last `windowMs`. It turns false on its own when
 * the window ends, so a "New" marker does not stay up after the reads stop.
 */
export function useIsRecent(time: number | undefined, windowMs: number): boolean {
  const remaining = time === undefined ? 0 : time + windowMs - Date.now();
  const [recent, setRecent] = useState(remaining > 0);

  useEffect(() => {
    if (remaining <= 0) {
      setRecent(false);
      return;
    }
    setRecent(true);
    const id = setTimeout(() => setRecent(false), remaining);
    return () => clearTimeout(id);
    // Only a new time restarts the window; `remaining` shrinks on every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [time, windowMs]);

  return recent;
}
