import React from 'react';
import { useUIStore, useDeviceStore, useOrgStore } from '@/stores';
import type { TabType } from '@/stores';
import { ReaderState } from '@/worker/types/reader';
import { Package2, Search, Settings, HelpCircle, Package, MapPinned, BarChart3, RadioTower, Radio, Lock, Bell, Contact } from 'lucide-react';
import { appVersion } from '@/version';
import { capabilityEntryForRoute } from '@/components/capability/registry';
import { getAppConfig } from '@/lib/appConfig';
import { NAV_LABELS } from '@/lib/routing/navLabels';
import { useCapabilityNavGate } from '@/hooks/capability/useCapability';

interface NavItemProps {
  id: TabType;
  label: string;
  icon: React.ReactNode;
  isActive: boolean;
  onClick: () => void;
  tooltip: string;
  /** Capability `locked` presentation — a visible teaser routing to the upsell. */
  locked?: boolean;
}

const NavItem: React.FC<NavItemProps> = ({ id, label, icon, isActive, onClick, tooltip, locked = false }) => {
  // The nav list scrolls, and a scrolling box clips anything positioned inside
  // it, so the tooltip is placed against the window from the button's rect.
  const [tooltipPos, setTooltipPos] = React.useState<{ top: number; left: number } | null>(null);
  const buttonRef = React.useRef<HTMLButtonElement>(null);

  // That position is read once, so it is wrong as soon as anything the button
  // sits in scrolls: close the tooltip then. Scroll events do not bubble, hence
  // the capture.
  React.useEffect(() => {
    if (!tooltipPos) return;
    const close = (e: Event) => {
      if ((e.target as Node).contains(buttonRef.current)) setTooltipPos(null);
    };
    window.addEventListener('scroll', close, true);
    return () => window.removeEventListener('scroll', close, true);
  }, [tooltipPos]);

  return (
    <button
      ref={buttonRef}
      onClick={onClick}
      onMouseEnter={(e) => {
        const rect = e.currentTarget.getBoundingClientRect();
        setTooltipPos({ top: rect.top + rect.height / 2, left: rect.right });
      }}
      onMouseLeave={() => setTooltipPos(null)}
      title={tooltip}
      data-testid={`menu-item-${id}`}
      className={`relative flex items-center w-full px-3 py-2 text-left rounded-lg text-sm font-medium transition-colors ${
        isActive
          ? 'bg-blue-600 text-white'
          : 'text-gray-700 dark:text-gray-300 hover:bg-gray-100 dark:hover:bg-gray-700'
      }`}
    >
      <div className="flex items-center">
        <div className="w-5 h-5 mr-3">
          {icon}
        </div>
        {label}
      </div>
      {locked && (
        <Lock
          className="w-3.5 h-3.5 ml-auto opacity-60"
          aria-label="Not enabled for your organization"
          data-testid={`menu-item-${id}-locked`}
        />
      )}
      {tooltipPos && tooltip && (
        <div
          role="tooltip"
          style={tooltipPos}
          className="fixed -translate-y-1/2 ml-2 w-64 p-3 bg-gray-900 text-white text-sm rounded-lg shadow-lg z-50 pointer-events-none"
        >
          <div className="relative">
            <div className="absolute top-1/2 -left-2 -translate-y-1/2 w-0 h-0 border-t-[6px] border-t-transparent border-b-[6px] border-b-transparent border-r-[6px] border-r-gray-900"></div>
            {tooltip}
          </div>
        </div>
      )}
    </button>
  );
};

interface CapabilityNavItemProps {
  route: TabType;
  isActive: boolean;
  onClick: () => void;
}

/**
 * A nav entry whose label, icon, tooltip and presentation come from the
 * capability registry (TRA-1026 / ADR 0002). Renders nothing when the entry is
 * `hidden` — either an ungated `absent` capability, or the capability set not
 * yet loaded, which fails closed so nothing flashes on and back off.
 *
 * Role gating stays at the call site: capability answers "did the org buy it",
 * role answers "may this user touch it". Both must pass.
 */
const CapabilityNavItem: React.FC<CapabilityNavItemProps> = ({ route, isActive, onClick }) => {
  const gate = useCapabilityNavGate(route);
  const entry = capabilityEntryForRoute(route);

  if (!entry || gate === 'hidden') return null;

  const Icon = entry.icon;
  return (
    <NavItem
      id={route}
      label={entry.label}
      isActive={isActive}
      onClick={onClick}
      icon={<Icon className="w-5 h-5" />}
      tooltip={entry.tooltip}
      locked={gate === 'locked'}
    />
  );
};

export default function TabNavigation() {
  // Read directly from store to avoid race conditions
  const activeTab = useUIStore((state) => state.activeTab);
  const readerState = useDeviceStore((state) => state.readerState);
  const currentRole = useOrgStore((state) => state.currentRole);
  const { setActiveTab } = useUIStore.getState();

  // Device management (Readers, Outputs, Live Reads) lives under Settings and is
  // reachable by Operator and above. Org/user/billing settings stay owner/admin
  // only — those are gated separately in OrgSwitcher.
  const canManageDevices =
    !!currentRole && ['owner', 'admin', 'manager', 'operator'].includes(currentRole);
  // Geofence defaults are org-wide tuning — admin-only, matching the backend.
  const isAdmin = currentRole === 'owner' || currentRole === 'admin';
  
  // Handle browser back button navigation
  React.useEffect(() => {
    // Handle browser back button
    const handlePopState = (event: PopStateEvent) => {
      if (event.state?.tab) {
        setActiveTab(event.state.tab);
      }
    };
    
    // Add event listener
    window.addEventListener('popstate', handlePopState);
    
    // Set initial state
    // The state holds the tab alone; the URL keeps the hash's query (e.g.
    // `#assets?id=5`). A query in the state would reach setActiveTab on Back,
    // and App's store subscriber would append the query a second time.
    const hash = window.location.hash.slice(1);
    const initialTab = hash.split('?')[0] || activeTab;
    window.history.replaceState({ tab: initialTab }, '', `#${hash || initialTab}`);
    
    return () => {
      window.removeEventListener('popstate', handlePopState);
    };
  }, [activeTab, setActiveTab]);
  
  const handleTabClick = (tab: TabType) => {
    setActiveTab(tab);
    // Push new state to browser history
    window.history.pushState({ tab }, '', `#${tab}`);
  };

  // Get device status display
  const getDeviceStatus = () => {
    switch (readerState) {
      case ReaderState.DISCONNECTED:
        return { text: 'Disconnected', color: 'text-red-600 dark:text-red-400', bgColor: 'bg-red-100 dark:bg-red-900' };
      case ReaderState.CONNECTING:
        return { text: 'Connecting', color: 'text-yellow-600 dark:text-yellow-400', bgColor: 'bg-yellow-100 dark:bg-yellow-900' };
      case ReaderState.CONNECTED:
        return { text: 'Connected', color: 'text-green-600 dark:text-green-400', bgColor: 'bg-green-100 dark:bg-green-900' };
      case ReaderState.CONFIGURING:
        return { text: 'Configuring', color: 'text-blue-600 dark:text-blue-400', bgColor: 'bg-blue-100 dark:bg-blue-900' };
      case ReaderState.BUSY:
        return { text: 'Scanning', color: 'text-purple-600 dark:text-purple-400', bgColor: 'bg-purple-100 dark:bg-purple-900' };
      case ReaderState.SCANNING:
        return { text: 'Scanning', color: 'text-purple-600 dark:text-purple-400', bgColor: 'bg-purple-100 dark:bg-purple-900' };
      case ReaderState.ERROR:
        return { text: 'Error', color: 'text-red-600 dark:text-red-400', bgColor: 'bg-red-100 dark:bg-red-900' };
      default:
        return { text: 'Unknown', color: 'text-gray-600 dark:text-gray-400', bgColor: 'bg-gray-100 dark:bg-gray-800' };
    }
  };

  const deviceStatus = getDeviceStatus();
  
  return (
    <div className="flex flex-col h-full">
      {/* TrakRF Logo and Title */}
      <div className="p-6 border-b border-gray-200 dark:border-gray-700">
        <div className="relative group">
          <div className="flex items-center">
            <img src="/logo.png" alt="TrakRF Logo" className="w-8 h-8 mr-3" />
            <div>
              <h1 className="text-lg font-bold text-gray-900 dark:text-gray-100">TrakRF</h1>
              <p className="text-sm text-gray-500 dark:text-gray-400">Handheld Tag Reader</p>
              <p className="text-xs text-gray-400 dark:text-gray-500 mt-0.5">{appVersion}</p>
            </div>
          </div>

          {/* Attribution Tooltip */}
          <div className="absolute left-0 top-full mt-2 w-80 p-4 bg-gray-900 text-white text-xs rounded-lg shadow-xl z-50 opacity-0 invisible group-hover:opacity-100 group-hover:visible transition-all duration-200 pointer-events-none">
            <div className="space-y-2">
              <div>
                <div className="font-semibold mb-1">Built with:</div>
                <div className="text-gray-300">React, TypeScript, Vite, Tailwind CSS, Zustand</div>
              </div>
              <div className="border-t border-gray-700 pt-2">
                <div className="font-semibold mb-1">Sound Effects:</div>
                <div className="text-gray-300">
                  CC BY 3.0 US from{' '}
                  <span className="text-blue-400">rcptones.com/dev_tones/</span>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      {/* Device Status */}
      <div className="px-6 py-4 border-b border-gray-200 dark:border-gray-700">
        <div className="text-sm text-gray-600 dark:text-gray-400 mb-2">Device Status</div>
        <div className="flex items-center">
          <div className={`w-2 h-2 rounded-full mr-2 ${deviceStatus.bgColor.replace('bg-', 'bg-').replace('-100', '-600')} ${(readerState === ReaderState.SCANNING || readerState === ReaderState.BUSY) ? 'animate-pulse' : ''}`}></div>
          <span className={`text-sm font-medium ${deviceStatus.color}`}>
            {deviceStatus.text}
          </span>
        </div>
      </div>

      {/* Navigation Items.

          There is deliberately no signed-out branch here (TRA-1057). Ungated
          entries render for everyone and the *route* decides what they show —
          `lib/routing/routePolicy.ts` owns that answer, and signed-out resolves
          to a card explaining the surface plus a trial/login path. Hiding them
          here would close the shop window and duplicate a decision that lives
          in one place. Capability entries hide via `no-org` (TRA-1026); role
          entries hide via the role checks below. */}
      <div className="flex-1 min-h-0 overflow-y-auto px-6 py-4" data-testid="nav-scroll">
        <nav className="space-y-2">
          <NavItem
            id="scan"
            label="Scan"
            isActive={activeTab === 'scan'}
            onClick={() => handleTabClick('scan')}
            icon={<Package2 className="w-5 h-5" />}
            tooltip="Read tags and check what's missing from your list"
          />

          <NavItem
            id="locate"
            label="Locate"
            isActive={activeTab === 'locate'}
            onClick={() => handleTabClick('locate')}
            icon={<Search className="w-5 h-5" />}
            tooltip="Find a specific item by walking around with the scanner"
          />

          {/* Capability-gated (TRA-1065). `absent` presentation: an org without
              the `kitting` grant sees no entry at all. Label, icon and tooltip
              now come from the capability registry. */}
          <CapabilityNavItem
            route="kits"
            isActive={activeTab === 'kits'}
            onClick={() => handleTabClick('kits')}
          />

          <NavItem
            id="assets"
            label="Assets"
            isActive={activeTab === 'assets'}
            onClick={() => handleTabClick('assets')}
            icon={<Package className="w-5 h-5" />}
            tooltip="Manage your assets - create, view, and track asset information"
          />

          <NavItem
            id="locations"
            label="Locations"
            isActive={activeTab === 'locations'}
            onClick={() => handleTabClick('locations')}
            icon={<MapPinned className="w-5 h-5" />}
            tooltip="Manage your locations - create, view, and organize location data"
          />

          <NavItem
            id="reports"
            label="Reports"
            isActive={activeTab === 'reports' || activeTab === 'reports-history'}
            onClick={() => handleTabClick('reports')}
            icon={<BarChart3 className="w-5 h-5" />}
            tooltip="View asset location reports and movement history"
          />

          {getAppConfig().notificationsEnabled && (
            <>
              <NavItem
                id="notifications"
                label="Notifications"
                isActive={activeTab === 'notifications'}
                onClick={() => handleTabClick('notifications')}
                icon={<Bell className="w-5 h-5" />}
                tooltip="Alerts sent to asset subscribers — who was notified, when, and how"
              />

              <NavItem
                id="notification-contacts"
                label="Contacts"
                isActive={activeTab === 'notification-contacts'}
                onClick={() => handleTabClick('notification-contacts')}
                icon={<Contact className="w-5 h-5" />}
                tooltip="People who receive asset alerts by email or SMS"
              />
            </>
          )}

          {/* Capability-gated. `absent` presentation: no trace without the grant. */}
          <CapabilityNavItem
            route="mustering"
            isActive={activeTab === 'mustering'}
            onClick={() => handleTabClick('mustering')}
          />

          <NavItem
            id="settings"
            label="Settings"
            isActive={activeTab === 'settings'}
            onClick={() => handleTabClick('settings')}
            icon={<Settings className="w-5 h-5" />}
            tooltip="Configure device and application settings"
          />

          {/* Device-management sub-options under Settings — Operator and above.
              Live Reads lives in the Readers area, alongside the reader list. */}
          {canManageDevices && (
            <div
              data-testid="device-management-subnav"
              className="ml-4 pl-3 border-l border-gray-200 dark:border-gray-700 space-y-2"
            >
              <NavItem
                id="scan-devices"
                label={NAV_LABELS['scan-devices']}
                isActive={activeTab === 'scan-devices'}
                onClick={() => handleTabClick('scan-devices')}
                icon={<RadioTower className="w-5 h-5" />}
                tooltip="Manage scan devices (readers) and their scan points"
              />

              <NavItem
                id="live-reads"
                label={NAV_LABELS['live-reads']}
                isActive={activeTab === 'live-reads'}
                onClick={() => handleTabClick('live-reads')}
                icon={<Radio className="w-5 h-5" />}
                tooltip="Live reader feed — every tag read with age expiry, for antenna placement and RSSI coverage tuning"
              />

              {/* Outputs and Geofence defaults are the geofence surface's nav —
                  the same two route groups the backend gates with
                  requireCap(capability.Geofence). `locked` presentation: the
                  entries stay visible without the grant and route to the upsell. */}
              <CapabilityNavItem
                route="output-devices"
                isActive={activeTab === 'output-devices'}
                onClick={() => handleTabClick('output-devices')}
              />

              {isAdmin && (
                <CapabilityNavItem
                  route="org-geofence-defaults"
                  isActive={activeTab === 'org-geofence-defaults'}
                  onClick={() => handleTabClick('org-geofence-defaults')}
                />
              )}
            </div>
          )}

          <NavItem
            id="help"
            label="Help"
            isActive={activeTab === 'help'}
            onClick={() => handleTabClick('help')}
            icon={<HelpCircle className="w-5 h-5" />}
            tooltip="Quick answers to common questions"
          />
        </nav>
      </div>
    </div>
  );
}