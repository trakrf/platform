// Runtime app config, published onto window.__APP_CONFIG__ by an inline script
// the backend injects into index.html at serve time (TRA-853). This keeps
// environment identity out of the build: one immutable bundle renders the
// correct banner, and reports errors to the right place, in any environment
// based on the pod's env.

export interface AppConfig {
  environmentLabel: string;
  // Frontend Sentry DSN. Empty turns error reporting off.
  sentryDsn: string;
  // Sentry environment tag: the backend's APP_ENV, so the frontend and backend
  // events of one deploy share a name.
  sentryEnvironment: string;
  // Shows the notification screens: the backend can send alerts by email or SMS.
  notificationsEnabled: boolean;
}

declare global {
  interface Window {
    __APP_CONFIG__?: {
      environmentLabel?: string;
      sentryDsn?: string;
      sentryEnvironment?: string;
      notificationsEnabled?: boolean;
    };
  }
}

// Reads the injected config fresh each call. Defaults to an empty label when
// the global is absent (local dev, or index.html served without the backend).
export function getAppConfig(): AppConfig {
  const raw = typeof window !== 'undefined' ? window.__APP_CONFIG__ : undefined;
  return {
    environmentLabel: raw?.environmentLabel ?? '',
    sentryDsn: raw?.sentryDsn ?? '',
    sentryEnvironment: raw?.sentryEnvironment ?? '',
    // On when absent, so local dev without the backend's page keeps the screens.
    notificationsEnabled: raw?.notificationsEnabled ?? true,
  };
}

// True for any deployed non-production environment (preview, GKE dry-run, etc.).
// Drives both the environment banner's visibility and the SPA's test-hook gate,
// mirroring the backend testhandler's "APP_ENV != production" rule.
export function isNonProd(label: string): boolean {
  return label !== '' && label !== 'prod' && label !== 'production';
}
