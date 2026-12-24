import { describe, it, expect, vi, beforeEach } from 'vitest';

vi.mock('@sentry/react', () => ({
  init: vi.fn(),
  captureException: vi.fn(),
}));

import * as Sentry from '@sentry/react';
import { initSentry, testSentry, stripUrlQuery, scrubEvent, scrubBreadcrumb } from './sentry';

const cfg = (sentryDsn: string, sentryEnvironment = '') => ({
  environmentLabel: '',
  sentryDsn,
  sentryEnvironment,
});

beforeEach(() => {
  vi.mocked(Sentry.init).mockClear();
  vi.mocked(Sentry.captureException).mockClear();
});

describe('initSentry', () => {
  it('starts Sentry with the runtime DSN and environment', () => {
    expect(initSentry(cfg('https://public@o1.ingest.sentry.io/2', 'production'))).toBe(true);
    expect(Sentry.init).toHaveBeenCalledWith({
      dsn: 'https://public@o1.ingest.sentry.io/2',
      environment: 'production',
      beforeSend: scrubEvent,
      beforeBreadcrumb: scrubBreadcrumb,
    });
  });

  it('stays off without a DSN', () => {
    expect(initSentry(cfg(''))).toBe(false);
    expect(Sentry.init).not.toHaveBeenCalled();
  });
});

describe('testSentry', () => {
  it('sends a test event when configured', () => {
    vi.spyOn(console, 'log').mockImplementation(() => {});
    testSentry(cfg('https://public@o1.ingest.sentry.io/2', 'preview'));
    expect(Sentry.captureException).toHaveBeenCalledOnce();
  });

  it('warns and sends nothing when not configured', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    testSentry(cfg(''));
    expect(Sentry.captureException).not.toHaveBeenCalled();
    expect(warn).toHaveBeenCalled();
  });
});

describe('stripUrlQuery', () => {
  it.each([
    ['https://app.trakrf.id/#reset-password?token=SECRET', 'https://app.trakrf.id/#reset-password'],
    ['https://app.trakrf.id/#accept-invite?token=SECRET', 'https://app.trakrf.id/#accept-invite'],
    [
      'https://app.trakrf.id/#login?returnTo=accept-invite&token=SECRET&email=a@b.c',
      'https://app.trakrf.id/#login',
    ],
    ['/api/v1/auth/invitation-info?token=SECRET', '/api/v1/auth/invitation-info'],
    ['https://app.trakrf.id/?x=1#assets?id=2', 'https://app.trakrf.id/#assets'],
    ['https://app.trakrf.id/#assets', 'https://app.trakrf.id/#assets'],
  ])('%s → %s', (input, want) => {
    expect(stripUrlQuery(input)).toBe(want);
  });
});

describe('scrubEvent', () => {
  it('removes tokens from the page URL, query string and Referer', () => {
    const event = scrubEvent({
      type: undefined,
      request: {
        url: 'https://app.trakrf.id/#reset-password?token=SECRET',
        query_string: 'token=SECRET',
        headers: { Referer: 'https://app.trakrf.id/#accept-invite?token=SECRET', 'User-Agent': 'x' },
      },
    });
    expect(JSON.stringify(event)).not.toContain('SECRET');
    expect(event.request?.url).toBe('https://app.trakrf.id/#reset-password');
    expect(event.request?.headers).toEqual({ 'User-Agent': 'x' });
  });
});

describe('scrubEvent stack frames', () => {
  it('removes tokens from a frame filename that is the page URL', () => {
    const event = scrubEvent({
      type: undefined,
      exception: {
        values: [
          {
            type: 'Error',
            value: 'widget failed',
            stacktrace: {
              frames: [
                { filename: 'https://app.trakrf.id/#reset-password?token=SECRET', lineno: 1 },
                { filename: 'https://app.trakrf.id/assets/index-abc.js', lineno: 9 },
              ],
            },
          },
        ],
      },
    });
    expect(JSON.stringify(event)).not.toContain('SECRET');
    const frames = event.exception?.values?.[0].stacktrace?.frames;
    expect(frames?.[0].filename).toBe('https://app.trakrf.id/#reset-password');
    expect(frames?.[1].filename).toBe('https://app.trakrf.id/assets/index-abc.js');
  });
});

describe('scrubBreadcrumb', () => {
  it('removes tokens from navigation and fetch breadcrumbs', () => {
    const nav = scrubBreadcrumb({
      category: 'navigation',
      data: { from: '/#login?token=SECRET', to: '/#accept-invite?token=SECRET' },
    });
    const fetchCrumb = scrubBreadcrumb({
      category: 'fetch',
      data: { url: '/api/v1/auth/invitation-info?token=SECRET', method: 'GET', status_code: 200 },
    });
    expect(JSON.stringify([nav, fetchCrumb])).not.toContain('SECRET');
    expect(fetchCrumb.data?.status_code).toBe(200);
  });
});
