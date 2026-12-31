import { initSentry, testSentry } from '@/lib/sentry';

// Error reporting is configured at runtime from the app config the backend
// injects, not baked into the build.
initSentry();

// Expose testSentry helper for manual verification in any environment
// Usage: window.testSentry() in browser console
(window as unknown as { testSentry: () => void }).testSentry = () => testSentry();

import React from 'react';
import ReactDOM from 'react-dom/client';
import { QueryClientProvider } from '@tanstack/react-query';
import App from './App';
import './styles/globals.css';
import { queryClient } from '@/lib/queryClient';
import { getAppConfig, isNonProd } from '@/lib/appConfig';

// Function to initialize the app - only called in non-test environments
function initializeApp() {
  const rootElement = document.getElementById('root');
  if (rootElement) {
    ReactDOM.createRoot(rootElement).render(
      <React.StrictMode>
        <QueryClientProvider client={queryClient}>
          <App />
        </QueryClientProvider>
      </React.StrictMode>,
    );
  }
}

// Expose test hooks in dev and in non-production deployed envs (preview, gke).
// Mirrors backend testhandler's "APP_ENV != production" gate. Runtime-driven
// via the injected app config (TRA-853) so the same bundle gates correctly in
// every environment — including the GKE dry-run, which the old build-time
// `=== 'preview'` check would have missed.
if (import.meta.env.DEV || isNonProd(getAppConfig().environmentLabel)) {
  import('./stores').then((stores) => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    (window as unknown as { __ZUSTAND_STORES__: any }).__ZUSTAND_STORES__ = {
      deviceStore: stores.useDeviceStore,
      tagStore: stores.useTagStore,
      uiStore: stores.useUIStore,
      settingsStore: stores.useSettingsStore,
      packetStore: stores.usePacketStore,
      barcodeStore: stores.useBarcodeStore,
      orgStore: stores.useOrgStore,
      authStore: stores.useAuthStore,
      kitStore: stores.useKitStore,
      // locateStore was the one store missing here, so e2e tests had no way to
      // reset the RSSI ring buffer between runs (TRA-1088).
      locateStore: stores.useLocateStore
    };
  });

  // Expose DeviceManager for testing
  import('./lib/device/device-manager').then(({ DeviceManager }) => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    (window as unknown as { DeviceManager: any }).DeviceManager = DeviceManager;
  });

  // Create a global worker reference for testing
  (window as unknown as { __WORKER_DEVICE__: null }).__WORKER_DEVICE__ = null;
}

// Initialize the app - moved back to direct call
initializeApp();
