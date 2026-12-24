import * as Sentry from '@sentry/react';
import type { Breadcrumb, ErrorEvent } from '@sentry/react';
import { getAppConfig, type AppConfig } from '@/lib/appConfig';

// Drops the query string from a URL, including a query inside the hash. The
// SPA routes on the hash and carries live secrets there (password reset and
// invite tokens, invitee emails), so `#reset-password?token=…` keeps only
// `#reset-password`.
export function stripUrlQuery(url: string): string {
  const hashAt = url.indexOf('#');
  const base = hashAt === -1 ? url : url.slice(0, hashAt);
  const hash = hashAt === -1 ? '' : url.slice(hashAt);
  const cut = (s: string) => {
    const q = s.indexOf('?');
    return q === -1 ? s : s.slice(0, q);
  };
  return cut(base) + cut(hash);
}

export function scrubEvent(event: ErrorEvent): ErrorEvent {
  if (event.request) {
    if (event.request.url) {
      event.request.url = stripUrlQuery(event.request.url);
    }
    delete event.request.query_string;
    if (event.request.headers) {
      // The Referer header is a full page URL, token included.
      delete event.request.headers.Referer;
      delete event.request.headers.referer;
    }
  }
  // An error with no script URL gets a frame whose filename is the page URL.
  for (const ex of event.exception?.values ?? []) {
    for (const frame of ex.stacktrace?.frames ?? []) {
      if (frame.filename) {
        frame.filename = stripUrlQuery(frame.filename);
      }
    }
  }
  return event;
}

export function scrubBreadcrumb(breadcrumb: Breadcrumb): Breadcrumb {
  const data = breadcrumb.data;
  if (data) {
    for (const key of ['url', 'from', 'to']) {
      if (typeof data[key] === 'string') {
        data[key] = stripUrlQuery(data[key]);
      }
    }
  }
  return breadcrumb;
}

// Starts error reporting from the runtime config the backend injects, so one
// build reports to the right place in every environment. Returns whether
// Sentry was started; with no DSN it stays off.
export function initSentry(cfg: AppConfig = getAppConfig()): boolean {
  if (!cfg.sentryDsn) {
    return false;
  }
  Sentry.init({
    dsn: cfg.sentryDsn,
    environment: cfg.sentryEnvironment || undefined,
    beforeSend: scrubEvent,
    beforeBreadcrumb: scrubBreadcrumb,
  });
  return true;
}

// Sends a test event, for checking a deploy by hand: window.testSentry() in the
// browser console.
export function testSentry(cfg: AppConfig = getAppConfig()): void {
  if (!cfg.sentryDsn) {
    console.warn('Sentry not configured (no frontend Sentry DSN in the app config)');
    return;
  }
  Sentry.captureException(new Error('Manual Sentry test from browser console'));
  console.log('✅ Test error sent to Sentry! Check dashboard for environment:', cfg.sentryEnvironment);
}
