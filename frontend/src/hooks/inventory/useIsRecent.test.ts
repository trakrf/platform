import { describe, it, expect, vi, afterEach } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { useIsRecent } from './useIsRecent';

afterEach(() => vi.useRealTimers());

describe('useIsRecent', () => {
  it('is true for a time inside the window, then turns false when the window ends', () => {
    vi.useFakeTimers();
    const seen = Date.now() - 1000;
    const { result } = renderHook(() => useIsRecent(seen, 3000));
    expect(result.current).toBe(true);
    act(() => { vi.advanceTimersByTime(2100); });
    expect(result.current).toBe(false);
  });

  it('is false for an older time', () => {
    const { result } = renderHook(() => useIsRecent(Date.now() - 5000, 3000));
    expect(result.current).toBe(false);
  });

  it('is false with no time', () => {
    const { result } = renderHook(() => useIsRecent(undefined, 3000));
    expect(result.current).toBe(false);
  });
});
