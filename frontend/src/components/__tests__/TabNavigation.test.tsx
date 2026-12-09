import '@testing-library/jest-dom';
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup, act } from '@testing-library/react';
import TabNavigation from '@/components/TabNavigation';
import { useUIStore, useDeviceStore, useOrgStore } from '@/stores';
import { useAuthStore } from '@/stores/authStore';
import { ReaderState } from '@/worker/types/reader';
import { appVersion } from '@/version';
import * as registry from '@/components/capability/registry';

/** Set the current org's capability grants; `null` models "profile not loaded". */
function setCapabilities(capabilities: string[] | null, role = 'owner') {
  useAuthStore.setState({ isAuthenticated: true } as never);
  useOrgStore.setState({
    currentRole: role,
    currentOrg:
      capabilities === null
        ? null
        : ({
            id: 1,
            name: 'Acme',
            identifier: 'acme',
            role,
            is_entitled: true,
            subscription_enabled: true,
            subscription_expires_at: null,
            capabilities,
          } as never),
  } as never);
}

describe('TabNavigation', () => {
  beforeEach(() => {
    // Set default store states
    useUIStore.setState({ activeTab: 'scan' });
    useDeviceStore.setState({ readerState: ReaderState.DISCONNECTED });
    // Default to no org role; device-management tests opt into a role.
    // Auth/org are reset too so capability tests can't leak into the rest.
    useAuthStore.setState({ isAuthenticated: false } as never);
    useOrgStore.setState({ currentRole: null, currentOrg: null } as never);
  });

  afterEach(() => {
    cleanup();
    useAuthStore.setState({ isAuthenticated: false } as never);
    useOrgStore.setState({ currentRole: null, currentOrg: null } as never);
  });

  it('should render all navigation items with correct labels', () => {
    render(<TabNavigation />);
    expect(screen.getByText('Scan')).toBeInTheDocument();
    expect(screen.getByText('Locate')).toBeInTheDocument();
    expect(screen.getByText('Settings')).toBeInTheDocument();
    expect(screen.getByText('Help')).toBeInTheDocument();
  });

  it('should highlight active tab', () => {
    useUIStore.setState({ activeTab: 'scan' });
    render(<TabNavigation />);

    const scanButton = screen.getByText('Scan').closest('button');
    expect(scanButton).toHaveClass('bg-blue-600', 'text-white');

    const settingsButton = screen.getByText('Settings').closest('button');
    expect(settingsButton).not.toHaveClass('bg-blue-600');
  });

  it('should navigate when clicking nav items', () => {
    const mockSetActiveTab = vi.fn();
    useUIStore.getState().setActiveTab = mockSetActiveTab;

    render(<TabNavigation />);
    const scanButton = screen.getByText('Scan').closest('button');
    fireEvent.click(scanButton!);

    expect(mockSetActiveTab).toHaveBeenCalledWith('scan');
  });

  it('should show tooltips on hover', async () => {
    render(<TabNavigation />);
    const scanButton = screen.getByText('Scan').closest('button');

    fireEvent.mouseEnter(scanButton!);

    await waitFor(() => {
      expect(screen.getByText(/Read tags and check what's missing/)).toBeInTheDocument();
    });

    fireEvent.mouseLeave(scanButton!);

    await waitFor(() => {
      expect(screen.queryByText(/Read tags and check what's missing/)).not.toBeInTheDocument();
    });
  });

  // The tooltip is placed once, from where the entry was when the pointer came
  // in. Scroll the list and it would point at whatever moved into that spot.
  it('closes an open tooltip when the nav list scrolls', () => {
    render(<TabNavigation />);
    fireEvent.mouseEnter(screen.getByTestId('menu-item-scan'));
    expect(screen.getByRole('tooltip')).toBeInTheDocument();

    // A scroller the entry is not in leaves it alone.
    const elsewhere = document.body.appendChild(document.createElement('div'));
    fireEvent.scroll(elsewhere);
    elsewhere.remove();
    expect(screen.getByRole('tooltip')).toBeInTheDocument();

    fireEvent.scroll(screen.getByTestId('nav-scroll'));
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
  });

  it('shows no tooltip box for an entry that has no tooltip text', () => {
    const realEntryForRoute = registry.capabilityEntryForRoute;
    const spy = vi.spyOn(registry, 'capabilityEntryForRoute').mockImplementation((route) => {
      const entry = realEntryForRoute(route);
      return entry && { ...entry, tooltip: '' };
    });
    setCapabilities(['mustering']);
    render(<TabNavigation />);

    fireEvent.mouseEnter(screen.getByTestId('menu-item-mustering'));
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();

    // An entry with text, hovered the same way, still gets its box.
    fireEvent.mouseEnter(screen.getByTestId('menu-item-scan'));
    expect(screen.getByRole('tooltip')).toBeInTheDocument();
    spy.mockRestore();
  });

  it('should display correct device status for all states', () => {
    const testStates = [
      { state: ReaderState.DISCONNECTED, text: 'Disconnected', colorClass: 'text-red-600' },
      { state: ReaderState.CONNECTING, text: 'Connecting', colorClass: 'text-yellow-600' },
      { state: ReaderState.CONNECTED, text: 'Connected', colorClass: 'text-green-600' },
      { state: ReaderState.CONFIGURING, text: 'Configuring', colorClass: 'text-blue-600' },
      { state: ReaderState.BUSY, text: 'Scanning', colorClass: 'text-purple-600' },
      { state: ReaderState.SCANNING, text: 'Scanning', colorClass: 'text-purple-600' },
      { state: ReaderState.ERROR, text: 'Error', colorClass: 'text-red-600' }
    ];

    testStates.forEach(({ state, text, colorClass }) => {
      useDeviceStore.setState({ readerState: state });
      const { container } = render(<TabNavigation />);
      
      expect(screen.getByText(text)).toBeInTheDocument();
      const statusElement = screen.getByText(text);
      expect(statusElement).toHaveClass(colorClass);
      
      // Clean up for next iteration
      container.remove();
    });
  });

  it('should update URL hash when navigating', () => {
    const pushStateSpy = vi.spyOn(window.history, 'pushState');
    render(<TabNavigation />);
    
    const settingsButton = screen.getByText('Settings').closest('button');
    fireEvent.click(settingsButton!);
    
    expect(pushStateSpy).toHaveBeenCalledWith({ tab: 'settings' }, '', '#settings');
    pushStateSpy.mockRestore();
  });

  it('should handle browser back button navigation', () => {
    const mockSetActiveTab = vi.fn();
    useUIStore.getState().setActiveTab = mockSetActiveTab;
    
    render(<TabNavigation />);
    
    // Simulate browser back button
    const popStateEvent = new PopStateEvent('popstate', { state: { tab: 'scan' } });
    window.dispatchEvent(popStateEvent);

    expect(mockSetActiveTab).toHaveBeenCalledWith('scan');
  });

  it('should display TrakRF logo and version', () => {
    render(<TabNavigation />);
    expect(screen.getByText('TrakRF')).toBeInTheDocument();
    expect(screen.getByText('Handheld Tag Reader')).toBeInTheDocument();
    expect(screen.getByText(appVersion)).toBeInTheDocument();
  });

  it('should apply correct styling for dark mode', () => {
    // This test assumes dark mode class is applied at root level
    document.documentElement.classList.add('dark');
    render(<TabNavigation />);
    
    const navButtons = screen.getAllByRole('button');
    navButtons.forEach(button => {
      if (!button.classList.contains('bg-blue-600')) {
        expect(button).toHaveClass('dark:text-gray-300');
      }
    });
    
    document.documentElement.classList.remove('dark');
  });

  it('should verify Settings tooltip was updated', async () => {
    render(<TabNavigation />);
    const settingsButton = screen.getByText('Settings').closest('button');

    fireEvent.mouseEnter(settingsButton!);

    await waitFor(() => {
      expect(screen.getByText(/Configure device and application settings/)).toBeInTheDocument();
    });

    fireEvent.mouseLeave(settingsButton!);
  });

  describe('device management under Settings (TRA-930)', () => {
    // This used to assert the absence of the pre-TRA-930 label strings ("Scan
    // Devices", "Output Devices", "Live Reads"), which passed only because
    // nothing rendered those words — it never checked nesting. TRA-1071 renamed
    // the Live feed entry to "Live Reads", making that assertion false and the
    // gap visible. Assert the actual claim instead: these entries live inside the
    // Settings sub-group, not alongside the top-level tabs.
    it('nests the device-management entries under Settings rather than top level', () => {
      useOrgStore.setState({ currentRole: 'owner' });
      render(<TabNavigation />);

      const subnav = screen.getByTestId('device-management-subnav');
      expect(subnav).toContainElement(screen.getByTestId('menu-item-scan-devices'));
      expect(subnav).toContainElement(screen.getByTestId('menu-item-live-reads'));

      // Genuinely top-level tabs must not have been swept into the sub-group.
      expect(subnav).not.toContainElement(screen.getByTestId('menu-item-scan'));
      expect(subnav).not.toContainElement(screen.getByTestId('menu-item-settings'));
    });

    // These set a real signed-in org with the geofence grant: Outputs is
    // capability-gated as well as role-gated, and signed-out hides it outright.
    it('should show Readers, Live Reads, and Outputs sub-options for an operator', () => {
      setCapabilities(['geofence'], 'operator');
      render(<TabNavigation />);

      expect(screen.getByText('Readers')).toBeInTheDocument();
      expect(screen.getByText('Live Reads')).toBeInTheDocument();
      expect(screen.getByText('Outputs')).toBeInTheDocument();
    });

    it('should show device-management sub-options for owner/admin/manager', () => {
      for (const role of ['owner', 'admin', 'manager'] as const) {
        setCapabilities(['geofence'], role);
        const { unmount } = render(<TabNavigation />);
        expect(screen.getByText('Readers')).toBeInTheDocument();
        expect(screen.getByText('Outputs')).toBeInTheDocument();
        unmount();
      }
    });

    it('should hide device-management sub-options from a viewer', () => {
      setCapabilities(['geofence'], 'viewer');
      render(<TabNavigation />);

      expect(screen.queryByText('Readers')).not.toBeInTheDocument();
      expect(screen.queryByText('Live Reads')).not.toBeInTheDocument();
      expect(screen.queryByText('Outputs')).not.toBeInTheDocument();
      // The Settings entry itself remains visible to everyone.
      expect(screen.getByText('Settings')).toBeInTheDocument();
    });

    it('should navigate to the correct tab when clicking each sub-option', () => {
      const mockSetActiveTab = vi.fn();
      useUIStore.getState().setActiveTab = mockSetActiveTab;
      setCapabilities(['geofence'], 'operator');
      render(<TabNavigation />);

      fireEvent.click(screen.getByText('Readers').closest('button')!);
      expect(mockSetActiveTab).toHaveBeenCalledWith('scan-devices');

      fireEvent.click(screen.getByText('Live Reads').closest('button')!);
      expect(mockSetActiveTab).toHaveBeenCalledWith('live-reads');

      fireEvent.click(screen.getByText('Outputs').closest('button')!);
      expect(mockSetActiveTab).toHaveBeenCalledWith('output-devices');
    });
  });

  describe('capability gating (TRA-1026)', () => {
    it('renders Mustering with a lock without the grant (`locked`)', () => {
      setCapabilities(['geofence']);
      render(<TabNavigation />);

      expect(screen.getByText('Mustering')).toBeInTheDocument();
      expect(screen.getByTestId('menu-item-mustering-locked')).toBeInTheDocument();
    });

    it('shows Mustering normally with the grant', () => {
      setCapabilities(['mustering']);
      render(<TabNavigation />);

      expect(screen.getByText('Mustering')).toBeInTheDocument();
      expect(screen.queryByTestId('menu-item-mustering-locked')).not.toBeInTheDocument();
    });

    it('navigates to the mustering tab when granted', () => {
      const mockSetActiveTab = vi.fn();
      useUIStore.getState().setActiveTab = mockSetActiveTab;
      setCapabilities(['mustering']);
      render(<TabNavigation />);

      fireEvent.click(screen.getByText('Mustering').closest('button')!);
      expect(mockSetActiveTab).toHaveBeenCalledWith('mustering');
    });

    it('renders the geofence entries with a lock without the grant (`locked`)', () => {
      setCapabilities([]);
      render(<TabNavigation />);

      expect(screen.getByText('Outputs')).toBeInTheDocument();
      expect(screen.getByText('Geofence defaults')).toBeInTheDocument();
      expect(screen.getByTestId('menu-item-output-devices-locked')).toBeInTheDocument();
      expect(screen.getByTestId('menu-item-org-geofence-defaults-locked')).toBeInTheDocument();
    });

    it('drops the lock on the geofence entries once granted', () => {
      setCapabilities(['geofence']);
      render(<TabNavigation />);

      expect(screen.getByText('Outputs')).toBeInTheDocument();
      expect(screen.queryByTestId('menu-item-output-devices-locked')).not.toBeInTheDocument();
      expect(
        screen.queryByTestId('menu-item-org-geofence-defaults-locked')
      ).not.toBeInTheDocument();
    });

    it('still routes to the surface when a locked entry is clicked (upsell resolves it)', () => {
      const mockSetActiveTab = vi.fn();
      useUIStore.getState().setActiveTab = mockSetActiveTab;
      setCapabilities([]);
      render(<TabNavigation />);

      fireEvent.click(screen.getByText('Outputs').closest('button')!);
      expect(mockSetActiveTab).toHaveBeenCalledWith('output-devices');
    });

    it('renders no gated entry at all while the profile is loading (fail-closed)', () => {
      setCapabilities(null);
      render(<TabNavigation />);

      // Not even the locked teaser — a lock that appears mid-load reads as a
      // downgrade to anyone who actually holds the grant.
      expect(screen.queryByText('Mustering')).not.toBeInTheDocument();
      expect(screen.queryByText('Outputs')).not.toBeInTheDocument();
      expect(screen.queryByText('Geofence defaults')).not.toBeInTheDocument();
      // Ungated entries are unaffected.
      expect(screen.getByText('Readers')).toBeInTheDocument();
    });

    // Signed out there is no org, so no capability question to answer. Showing
    // a lock would offer "contact us to enable it for your organization" to a
    // visitor with no organization. Mustering used to escape this because it is
    // the only gated entry without a role condition wrapping it.
    it('renders no gated entry when signed out', () => {
      useAuthStore.setState({ isAuthenticated: false } as never);
      useOrgStore.setState({ currentRole: null, currentOrg: null } as never);
      render(<TabNavigation />);

      expect(screen.queryByText('Mustering')).not.toBeInTheDocument();
      expect(screen.queryByText('Outputs')).not.toBeInTheDocument();
      expect(screen.queryByText('Geofence defaults')).not.toBeInTheDocument();
      // Ungated entries are untouched — Scan and Locate work without an account.
      expect(screen.getByText('Scan')).toBeInTheDocument();
      expect(screen.getByText('Locate')).toBeInTheDocument();
    });

    it('keeps Geofence defaults admin-only even when granted', () => {
      setCapabilities(['geofence'], 'manager');
      render(<TabNavigation />);

      expect(screen.getByText('Outputs')).toBeInTheDocument();
      expect(screen.queryByText('Geofence defaults')).not.toBeInTheDocument();
    });

    it('updates nav state when the org switches from granted to ungated', () => {
      setCapabilities(['mustering', 'geofence']);
      const { rerender } = render(<TabNavigation />);
      expect(screen.queryByTestId('menu-item-mustering-locked')).not.toBeInTheDocument();
      expect(screen.queryByTestId('menu-item-output-devices-locked')).not.toBeInTheDocument();

      act(() => setCapabilities([]));
      rerender(<TabNavigation />);
      expect(screen.getByTestId('menu-item-mustering-locked')).toBeInTheDocument();
      expect(screen.getByTestId('menu-item-output-devices-locked')).toBeInTheDocument();
    });

    it('hides Kits entirely without the grant (`absent`)', () => {
      setCapabilities(['geofence']);
      render(<TabNavigation />);

      // `absent` means no trace at all — not a lock, not a disabled entry.
      expect(screen.queryByText('Kits')).not.toBeInTheDocument();
      expect(screen.queryByTestId('menu-item-kits')).not.toBeInTheDocument();
      expect(screen.queryByTestId('menu-item-kits-locked')).not.toBeInTheDocument();
    });

    it('shows Kits with the kitting grant, unlocked', () => {
      setCapabilities(['kitting']);
      render(<TabNavigation />);

      expect(screen.getByTestId('menu-item-kits')).toBeInTheDocument();
      expect(screen.queryByTestId('menu-item-kits-locked')).not.toBeInTheDocument();
    });

    it('hides Kits when signed out rather than teasing it', () => {
      setCapabilities(null);
      render(<TabNavigation />);

      expect(screen.queryByTestId('menu-item-kits')).not.toBeInTheDocument();
    });

    it('navigates to the kits tab when granted', () => {
      const mockSetActiveTab = vi.fn();
      useUIStore.getState().setActiveTab = mockSetActiveTab;
      setCapabilities(['kitting']);
      render(<TabNavigation />);

      fireEvent.click(screen.getByTestId('menu-item-kits'));
      expect(mockSetActiveTab).toHaveBeenCalledWith('kits');
    });
  });

  // TRA-1057. The signed-out nav is the shop window: the ungated core shows and
  // the route decides what it renders (a card, via routePolicy). Capability and
  // role entries hide through the mechanisms they already own. Pinned here so a
  // future change cannot quietly reintroduce a per-component auth conditional.
  describe('signed out', () => {
    it('shows the ungated core and nothing gated', () => {
      // beforeEach already leaves auth false and org/role null.
      render(<TabNavigation />);

      for (const label of ['Scan', 'Locate', 'Assets', 'Locations', 'Reports', 'Settings', 'Help']) {
        expect(screen.getByText(label), label).toBeInTheDocument();
      }

      // Capability-gated: hidden via the `no-org` state (TRA-1026).
      expect(screen.queryByText('Mustering')).not.toBeInTheDocument();
      expect(screen.queryByText('Outputs')).not.toBeInTheDocument();
      expect(screen.queryByText('Geofence defaults')).not.toBeInTheDocument();
      // Kits was part of the ungated core when TRA-1057 landed; TRA-1065 put it
      // behind `kitting`, so it now leaves the signed-out nav by the same
      // `no-org` path as every other gated entry.
      expect(screen.queryByText('Kits')).not.toBeInTheDocument();
      // Role-gated: hidden because there is no role.
      expect(screen.queryByText('Readers')).not.toBeInTheDocument();
      expect(screen.queryByText('Live Reads')).not.toBeInTheDocument();
    });

    it('renders no lock on the ungated core', () => {
      render(<TabNavigation />);

      // A lock means "your org didn't buy this" — false for a visitor with no org.
      // `kits` dropped off this list with TRA-1065: it is capability-gated now,
      // so it renders nothing at all when signed out and a lock assertion here
      // would pass vacuously. Its absence is asserted in the test above.
      for (const tab of ['assets', 'locations', 'reports']) {
        expect(screen.queryByTestId(`menu-item-${tab}-locked`)).not.toBeInTheDocument();
      }
    });
  });
});
