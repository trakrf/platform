import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
  getFreshnessStatus,
  isSeenToday,
  timeRangeBounds,
  formatDuration,
  formatRelativeTime,
  type TimeRangeFilter,
} from './utils';

describe('getFreshnessStatus', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-01-27T12:00:00Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('returns "live" for < 15 minutes ago', () => {
    const tenMinAgo = new Date('2025-01-27T11:50:00Z').toISOString();
    expect(getFreshnessStatus(tenMinAgo)).toBe('live');
  });

  it('returns "today" for 15 min - 24 hours ago', () => {
    const twoHoursAgo = new Date('2025-01-27T10:00:00Z').toISOString();
    expect(getFreshnessStatus(twoHoursAgo)).toBe('today');
  });

  it('returns "recent" for 1-7 days ago', () => {
    const threeDaysAgo = new Date('2025-01-24T12:00:00Z').toISOString();
    expect(getFreshnessStatus(threeDaysAgo)).toBe('recent');
  });

  it('returns "stale" for > 7 days ago', () => {
    const twoWeeksAgo = new Date('2025-01-13T12:00:00Z').toISOString();
    expect(getFreshnessStatus(twoWeeksAgo)).toBe('stale');
  });

  it('returns "live" at exactly 14 minutes', () => {
    const fourteenMinAgo = new Date('2025-01-27T11:46:00Z').toISOString();
    expect(getFreshnessStatus(fourteenMinAgo)).toBe('live');
  });

  it('returns "today" at exactly 15 minutes', () => {
    const fifteenMinAgo = new Date('2025-01-27T11:45:00Z').toISOString();
    expect(getFreshnessStatus(fifteenMinAgo)).toBe('today');
  });
});

describe('time range filtering', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-01-27T12:00:00Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  const fiveMinAgo = '2025-01-27T11:55:00Z';
  const twoHoursAgo = '2025-01-27T10:00:00Z';
  const threeDaysAgo = '2025-01-24T12:00:00Z';
  const twoWeeksAgo = '2025-01-13T12:00:00Z';

  describe('isSeenToday', () => {
    it.each([
      ['5 minutes ago', fiveMinAgo, true],
      ['2 hours ago', twoHoursAgo, true],
      ['3 days ago', threeDaysAgo, false],
      ['2 weeks ago', twoWeeksAgo, false],
    ])('seen %s', (_label, lastSeen, expected) => {
      expect(isSeenToday(lastSeen)).toBe(expected);
    });
  });

  // The ranges nest: Live is inside Today, which is inside Last 7 days.
  describe('timeRangeBounds', () => {
    // The predicate the server applies: seen_after is exclusive, seen_before
    // is inclusive.
    const serverKeeps = (lastSeen: string, filter: TimeRangeFilter) => {
      const { seen_after, seen_before } = timeRangeBounds(filter);
      const t = new Date(lastSeen).getTime();
      return (
        (seen_after === undefined || t > new Date(seen_after).getTime()) &&
        (seen_before === undefined || t <= new Date(seen_before).getTime())
      );
    };

    const cases: [string, string, Record<TimeRangeFilter, boolean>][] = [
      ['5 minutes ago', fiveMinAgo, { all: true, live: true, today: true, week: true, stale: false }],
      ['exactly 15 minutes ago', '2025-01-27T11:45:00Z', { all: true, live: false, today: true, week: true, stale: false }],
      ['2 hours ago', twoHoursAgo, { all: true, live: false, today: true, week: true, stale: false }],
      ['exactly 24 hours ago', '2025-01-26T12:00:00Z', { all: true, live: false, today: false, week: true, stale: false }],
      ['3 days ago', threeDaysAgo, { all: true, live: false, today: false, week: true, stale: false }],
      ['exactly 7 days ago', '2025-01-20T12:00:00Z', { all: true, live: false, today: false, week: false, stale: true }],
      ['2 weeks ago', twoWeeksAgo, { all: true, live: false, today: false, week: false, stale: true }],
    ];

    describe.each(cases)('seen %s', (_label, lastSeen, expected) => {
      it.each(Object.entries(expected) as [TimeRangeFilter, boolean][])(
        'filter "%s" -> %s',
        (filter, matches) => {
          expect(serverKeeps(lastSeen, filter)).toBe(matches);
        },
      );
    });

    it('agrees with the freshness status on each bound', () => {
      expect(isSeenToday('2025-01-26T12:00:00Z')).toBe(false);
      expect(getFreshnessStatus('2025-01-20T12:00:00Z')).toBe('stale');
    });

    it('gives the bounds as ISO timestamps', () => {
      expect(timeRangeBounds('all')).toEqual({});
      expect(timeRangeBounds('today')).toEqual({ seen_after: '2025-01-26T12:00:00.000Z' });
      expect(timeRangeBounds('stale')).toEqual({ seen_before: '2025-01-20T12:00:00.000Z' });
    });
  });
});

describe('formatDuration', () => {
  it('returns "—" for null', () => {
    expect(formatDuration(null)).toBe('—');
  });

  it('formats minutes only', () => {
    expect(formatDuration(120)).toBe('2m');
    expect(formatDuration(45 * 60)).toBe('45m');
  });

  it('formats hours and minutes', () => {
    expect(formatDuration(3700)).toBe('1h 1m');
    expect(formatDuration(2 * 3600 + 30 * 60)).toBe('2h 30m');
  });

  it('formats hours only when no remaining minutes', () => {
    expect(formatDuration(3600)).toBe('1h');
    expect(formatDuration(7200)).toBe('2h');
  });

  it('handles zero', () => {
    expect(formatDuration(0)).toBe('0m');
  });

  it('handles large values', () => {
    expect(formatDuration(24 * 3600)).toBe('24h');
    expect(formatDuration(100 * 3600 + 59 * 60)).toBe('100h 59m');
  });
});

describe('formatRelativeTime', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2025-01-27T12:00:00Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('returns "Just now" for < 1 minute', () => {
    const now = new Date('2025-01-27T11:59:30Z').toISOString();
    expect(formatRelativeTime(now)).toBe('Just now');
  });

  it('returns minutes ago', () => {
    const fiveMinAgo = new Date('2025-01-27T11:55:00Z').toISOString();
    expect(formatRelativeTime(fiveMinAgo)).toBe('5 min ago');
  });

  it('returns "1 hour ago" singular', () => {
    const oneHourAgo = new Date('2025-01-27T11:00:00Z').toISOString();
    expect(formatRelativeTime(oneHourAgo)).toBe('1 hour ago');
  });

  it('returns hours ago plural', () => {
    const threeHoursAgo = new Date('2025-01-27T09:00:00Z').toISOString();
    expect(formatRelativeTime(threeHoursAgo)).toBe('3 hours ago');
  });

  it('returns "Yesterday" for 1 day ago', () => {
    const yesterday = new Date('2025-01-26T12:00:00Z').toISOString();
    expect(formatRelativeTime(yesterday)).toBe('Yesterday');
  });

  it('returns days ago for 2-6 days', () => {
    const threeDaysAgo = new Date('2025-01-24T12:00:00Z').toISOString();
    expect(formatRelativeTime(threeDaysAgo)).toBe('3 days ago');
  });

  it('returns formatted date for > 7 days', () => {
    const twoWeeksAgo = new Date('2025-01-13T12:00:00Z').toISOString();
    expect(formatRelativeTime(twoWeeksAgo)).toBe('Jan 13');
  });
});
