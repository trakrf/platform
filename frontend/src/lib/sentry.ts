import * as Sentry from '@sentry/react';
import { getAppConfig, type AppConfig } from '@/lib/appConfig';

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
