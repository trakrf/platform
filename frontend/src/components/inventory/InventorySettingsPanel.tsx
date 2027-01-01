import { useEffect, useRef } from 'react';
import { X } from 'lucide-react';
import { TX_POWER_MIN_DBM, TX_POWER_MAX_DBM, TX_POWER_RANGE_DBM } from '@/utils/settingsValidation';

interface InventorySettingsPanelProps {
  isOpen: boolean;
  onToggle: () => void;
  rfPower: number;
  onRfPowerChange: (power: number) => void;
  showLeadingZeros: boolean;
  onShowLeadingZerosChange: (show: boolean) => void;
  autoClearOnSave: boolean;
  onAutoClearOnSaveChange: (enabled: boolean) => void;
  /** Where focus goes when the panel closes: the button that opened it. */
  returnFocusTo?: HTMLElement | null;
}

export function InventorySettingsPanel({
  isOpen,
  onToggle,
  rfPower,
  onRfPowerChange,
  showLeadingZeros,
  onShowLeadingZerosChange,
  autoClearOnSave,
  onAutoClearOnSaveChange,
  returnFocusTo = null,
}: InventorySettingsPanelProps) {
  const closeRef = useRef<HTMLButtonElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const returnFocusRef = useRef(returnFocusTo);
  returnFocusRef.current = returnFocusTo;
  // Closed by a tap elsewhere: focus stays where that tap put it.
  const closedByOutsideTapRef = useRef(false);
  const onToggleRef = useRef(onToggle);
  onToggleRef.current = onToggle;

  // It opens from the toolbar's ⋯ menu, far from here in the page, so keyboard
  // focus moves in when it opens and goes back when it closes.
  useEffect(() => {
    if (!isOpen) return;
    const focusedAtOpen = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    closeRef.current?.focus();
    closedByOutsideTapRef.current = false;
    const onPointerDown = (e: PointerEvent) => {
      if (panelRef.current && e.target instanceof Node && !panelRef.current.contains(e.target)) {
        closedByOutsideTapRef.current = true;
        onToggleRef.current();
      }
    };
    document.addEventListener('pointerdown', onPointerDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      if (closedByOutsideTapRef.current) return;
      // The menu item that was focused at opening is gone once its menu closes.
      const target = [returnFocusRef.current, focusedAtOpen].find((el) => el?.isConnected);
      target?.focus();
    };
  }, [isOpen]);

  // Above the phone's bottom bar and its round Scan button, so it never covers them.
  if (!isOpen) return null;

  return (
    <div
      ref={panelRef}
      className="fixed bottom-32 right-3 md:bottom-6 md:right-6 z-50"
      onKeyDown={(e) => {
        if (e.key === 'Escape') onToggle();
      }}
    >
        {/* On a phone held sideways it can be taller than the room above the bottom bar. */}
        <div className="bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700 rounded-lg shadow-xl p-4 w-72 sm:w-80 max-h-[calc(100dvh-9rem)] md:max-h-[calc(100dvh-3rem)] overflow-y-auto">
          <div className="flex items-center justify-between mb-4">
            <h3 className="text-sm font-semibold text-gray-900 dark:text-gray-100">Quick Settings</h3>
            <button
              ref={closeRef}
              onClick={onToggle}
              aria-label="Close settings"
              className="p-1 -m-1 rounded text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          <div className="mb-4">
            <label className="text-sm font-medium text-gray-700 dark:text-gray-300 flex items-center justify-between mb-2">
              <span>RF Power</span>
              <span className="text-sm font-bold text-blue-600 dark:text-blue-400">{rfPower} dBm EIRP</span>
            </label>
            <input
              type="range"
              min={TX_POWER_MIN_DBM}
              max={TX_POWER_MAX_DBM}
              step="1"
              value={rfPower}
              onChange={(e) => onRfPowerChange(parseFloat(e.target.value))}
              className="w-full h-2 bg-gray-200 dark:bg-gray-600 rounded-lg appearance-none cursor-pointer"
              style={{
                background: `linear-gradient(to right, #3b82f6 0%, #3b82f6 ${((rfPower - TX_POWER_MIN_DBM) / TX_POWER_RANGE_DBM) * 100}%, ${isOpen ? '#e5e7eb' : '#4b5563'} ${((rfPower - TX_POWER_MIN_DBM) / TX_POWER_RANGE_DBM) * 100}%, ${isOpen ? '#e5e7eb' : '#4b5563'} 100%)`
              }}
            />
            <div className="flex justify-between text-xs text-gray-500 dark:text-gray-400 mt-1">
              <span>Low</span>
              <span>Medium</span>
              <span>High</span>
            </div>
          </div>

          <label className="flex items-center cursor-pointer">
            <input
              type="checkbox"
              checked={showLeadingZeros}
              onChange={(e) => onShowLeadingZerosChange(e.target.checked)}
              className="w-4 h-4 text-blue-600 bg-gray-100 dark:bg-gray-700 border-gray-300 dark:border-gray-600 rounded focus:ring-blue-500"
            />
            <span className="ml-2 text-sm text-gray-700 dark:text-gray-300">Show Leading Zeros</span>
          </label>

          <label className="flex items-center cursor-pointer mt-3">
            <input
              type="checkbox"
              checked={autoClearOnSave}
              onChange={(e) => onAutoClearOnSaveChange(e.target.checked)}
              className="w-4 h-4 text-blue-600 bg-gray-100 dark:bg-gray-700 border-gray-300 dark:border-gray-600 rounded focus:ring-blue-500"
            />
            <span className="ml-2 text-sm text-gray-700 dark:text-gray-300">Auto-clear after Save</span>
          </label>
        </div>
    </div>
  );
}