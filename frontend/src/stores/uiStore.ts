/**
 * UI Store - Manages UI state including active tab and dialog visibility
 */
import { create } from 'zustand';

// Define tab types
export type TabType = 'scan' | 'settings' | 'locate' | 'kits' | 'help' | 'assets' | 'locations' | 'scan-devices' | 'output-devices' | 'live-reads' | 'reports' | 'reports-history' | 'notifications' | 'notification-contacts' | 'mustering' | 'login' | 'signup' | 'forgot-password' | 'reset-password' | 'create-org' | 'org-members' | 'org-settings' | 'org-geofence-defaults' | 'accept-invite' | 'api-keys' | 'webhooks' | 'admin-orgs' | 'profile' | 'unsubscribe';
export type TabId = TabType;

// Scan tab read mode (TRA-1031). Session-local, never persisted — always
// boots as 'rfid'; barcode is the secondary use case. 'camera' decodes
// barcodes from the device camera and needs no reader (TRA-1331).
export type ScanTabMode = 'rfid' | 'barcode' | 'camera';

/** Modes whose reads are barcodes: the CS108's scanner, or the camera. */
export function isBarcodeScanMode(mode: ScanTabMode): boolean {
  return mode === 'barcode' || mode === 'camera';
}

// Notification interface
interface Notification {
  id?: string;
  message: string;
  type?: 'info' | 'error' | 'success' | 'warning';
}

// UI Store interface
interface UIState {
  activeTab: TabId;
  scanTabMode: ScanTabMode;
  /** Where leaving Camera mode goes back to. */
  scanTabModeBeforeCamera: Exclude<ScanTabMode, 'camera'>;
  // Where Locate's "back to results" button returns to (TRA-1033 kit
  // handoff). Armed by a `return=` hash param, session-local.
  locateReturnTab: TabType | null;
  sidebarOpen: boolean;
  settingsOpen: boolean;
  contextMenuOpen: string | null;
  notifications: Notification[];
  showSettingsDialog: boolean;
}

interface UIActions {
  setActiveTab: (tab: TabId) => void;
  setScanTabMode: (mode: ScanTabMode) => void;
  /** Back to the mode used before Camera (RFID if Camera was the first). */
  leaveCameraMode: () => void;
  setLocateReturnTab: (tab: TabType | null) => void;
  setSidebarOpen: (open: boolean) => void;
  setSettingsOpen: (open: boolean) => void;
  setContextMenuOpen: (id: string | null) => void;
  addNotification: (notification: Omit<Notification, 'id'>) => void;
  removeNotification: (id: string) => void;
  setShowSettingsDialog: (show: boolean) => void;
}

export const useUIStore = create<UIState & UIActions>((set) => ({
  activeTab: 'scan',
  scanTabMode: 'rfid',
  scanTabModeBeforeCamera: 'rfid',
  locateReturnTab: null,
  sidebarOpen: false,
  settingsOpen: false,
  contextMenuOpen: null,
  notifications: [],
  showSettingsDialog: false,

  setActiveTab: (tab) => set({ activeTab: tab }),
  setScanTabMode: (mode) => set((state) =>
    mode === 'camera' && state.scanTabMode !== 'camera'
      ? { scanTabMode: mode, scanTabModeBeforeCamera: state.scanTabMode }
      : { scanTabMode: mode }
  ),
  leaveCameraMode: () => set((state) => ({ scanTabMode: state.scanTabModeBeforeCamera })),
  setLocateReturnTab: (tab) => set({ locateReturnTab: tab }),
  setSidebarOpen: (open) => set({ sidebarOpen: open }),
  setSettingsOpen: (open) => set({ settingsOpen: open }),
  setContextMenuOpen: (id) => set({ contextMenuOpen: id }),
  addNotification: (notification) => set((state) => ({
    notifications: [...state.notifications, { ...notification, id: Math.random().toString(36) }]
  })),
  removeNotification: (id) => set((state) => ({
    notifications: state.notifications.filter((n) => n.id !== id)
  })),
  setShowSettingsDialog: (show) => set({ showSettingsDialog: show }),
}));