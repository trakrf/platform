import { describe, it, expect, vi, beforeEach } from 'vitest';

vi.mock('@sentry/react', () => ({
  init: vi.fn(),
  captureException: vi.fn(),
}));

import * as Sentry from '@sentry/react';
import { initSentry, testSentry } from './sentry';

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
