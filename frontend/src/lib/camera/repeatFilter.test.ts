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
    const { isNew } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    vi.advanceTimersByTime(REPEAT_WINDOW_MS - 1);
    expect(isNew('A')).toBe(false);
  });

  it('accepts the same value again once it has been out of view for the window', () => {
    const { isNew } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    vi.advanceTimersByTime(REPEAT_WINDOW_MS);
    expect(isNew('A')).toBe(true);
  });

  it('accepts a different value at once', () => {
    const { isNew } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    expect(isNew('B')).toBe(true);
  });

  it('gives one read for a label held in view for 5 s', () => {
    const { isNew } = createRepeatFilter();
    let reads = 0;
    // One decode every 120 ms, as the scanner does.
    for (let t = 0; t <= 5000; t += 120) {
      if (isNew('A')) reads++;
      vi.advanceTimersByTime(120);
    }
    expect(reads).toBe(1);
  });

  it('does not count paused time as out of view', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    pause();
    vi.advanceTimersByTime(60_000);
    resume();
    expect(isNew('A')).toBe(false);
  });

  it('continues the window where it stopped, so a label that left is accepted again', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    vi.advanceTimersByTime(1000);
    pause();
    vi.advanceTimersByTime(60_000);
    resume();
    vi.advanceTimersByTime(REPEAT_WINDOW_MS - 1000);
    expect(isNew('A')).toBe(true);
  });

  it('keeps the first pause when paused twice, and ignores a resume without one', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    resume();
    expect(isNew('A')).toBe(true);
    pause();
    vi.advanceTimersByTime(60_000);
    pause();
    resume();
    resume();
    expect(isNew('A')).toBe(false);
  });
});
