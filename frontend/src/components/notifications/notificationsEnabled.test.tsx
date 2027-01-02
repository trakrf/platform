import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import TabNavigation from '@/components/TabNavigation';
import { useAuthStore } from '@/stores/authStore';
import { AssetNotificationsButton } from './AssetNotificationsButton';
import { NotificationBell } from './NotificationBell';
import { NotificationsGate } from './NotificationsGate';

const entitlement = { isLocked: false };
vi.mock('@/hooks/entitlement/useEntitlement', () => ({
  useEntitlement: () => entitlement,
}));
vi.mock('@/hooks/notifications/useNotificationAlerts', () => ({
  useNotificationAlerts: () => ({ alerts: [], total: 0, isLoading: false, error: null }),
}));

function renderAll() {
  render(
    <>
      <TabNavigation />
      <NotificationBell />
      <AssetNotificationsButton assetId={7} assetName="Cart" assetKey="A-7" />
      <AssetNotificationsButton assetId={8} assetName="Bed" assetKey="A-8" variant="button" />
      <NotificationsGate>
        <p>Alert list</p>
      </NotificationsGate>
    </>
  );
}

const ENTRY_POINTS = [
  'menu-item-notifications',
  'menu-item-notification-contacts',
  'header-notifications-bell',
  'asset-notifications-7',
  'asset-notifications-8',
];

describe('notification screens follow whether alerts can be sent', () => {
  beforeEach(() => {
    entitlement.isLocked = false;
    useAuthStore.setState({ isAuthenticated: true } as never);
  });
  afterEach(() => {
    cleanup();
    delete window.__APP_CONFIG__;
    useAuthStore.setState({ isAuthenticated: false } as never);
  });

  it('shows every entry point and the screens when sending is set up', () => {
    window.__APP_CONFIG__ = { notificationsEnabled: true };
    renderAll();
    for (const id of ENTRY_POINTS) expect(screen.getByTestId(id)).toBeInTheDocument();
    expect(screen.getByText('Alert list')).toBeInTheDocument();
  });

  it.each([false, true])(
    'hides them and says "not available", not the upsell, when it is not (locked: %s)',
    (isLocked) => {
      entitlement.isLocked = isLocked;
      window.__APP_CONFIG__ = { notificationsEnabled: false };
      renderAll();
      for (const id of ENTRY_POINTS) expect(screen.queryByTestId(id)).not.toBeInTheDocument();
      expect(screen.getByTestId('menu-item-reports')).toBeInTheDocument();
      expect(screen.queryByText('Alert list')).not.toBeInTheDocument();
      expect(screen.getByTestId('notifications-unavailable')).toBeInTheDocument();
      expect(screen.queryByTestId('capability-upsell-notifications')).not.toBeInTheDocument();
    }
  );
});
