import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { createRepeatFilter, REPEAT_WINDOW_MS, RESTART_WINDOW_MS } from './repeatFilter';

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

  it('does not read a label again when the camera is slow to refocus after a restart', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    pause();
    vi.advanceTimersByTime(60_000);
    resume();
    vi.advanceTimersByTime(3000);
    expect(isNew('A')).toBe(false);
  });

  it('accepts a label again once it has been out of view for the restart window', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    pause();
    vi.advanceTimersByTime(60_000);
    resume();
    vi.advanceTimersByTime(RESTART_WINDOW_MS);
    expect(isNew('A')).toBe(true);
  });

  it('goes back to the normal window once the label is seen after a restart', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    pause();
    resume();
    expect(isNew('A')).toBe(false);
    vi.advanceTimersByTime(REPEAT_WINDOW_MS);
    expect(isNew('A')).toBe(true);
  });

  it('accepts a label that had already left before the camera stopped', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    vi.advanceTimersByTime(REPEAT_WINDOW_MS);
    pause();
    vi.advanceTimersByTime(60_000);
    resume();
    expect(isNew('A')).toBe(true);
  });

  it('accepts a different label at once after a restart', () => {
    const { isNew, pause, resume } = createRepeatFilter();
    expect(isNew('A')).toBe(true);
    pause();
    resume();
    expect(isNew('B')).toBe(true);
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
