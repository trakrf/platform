import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { createRepeatFilter, REPEAT_WINDOW_MS } from './repeatFilter';

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('createRepeatFilter', () => {
  it('drops the same value inside the window', () => {
    const accept = createRepeatFilter();
    expect(accept('A')).toBe(true);
    vi.advanceTimersByTime(REPEAT_WINDOW_MS - 1);
    expect(accept('A')).toBe(false);
  });

  it('accepts the same value again once it has been out of view for the window', () => {
    const accept = createRepeatFilter();
    expect(accept('A')).toBe(true);
    vi.advanceTimersByTime(REPEAT_WINDOW_MS);
    expect(accept('A')).toBe(true);
  });

  it('accepts a different value at once', () => {
    const accept = createRepeatFilter();
    expect(accept('A')).toBe(true);
    expect(accept('B')).toBe(true);
  });

  it('gives one read for a label held in view for 5 s', () => {
    const accept = createRepeatFilter();
    let reads = 0;
    // One decode every 120 ms, as the scanner does.
    for (let t = 0; t <= 5000; t += 120) {
      if (accept('A')) reads++;
      vi.advanceTimersByTime(120);
    }
    expect(reads).toBe(1);
  });
});
