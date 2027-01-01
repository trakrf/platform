import { Menu } from '@headlessui/react';
import { Check, MoreHorizontal, Settings, Trash2, Upload, Volume2, VolumeX } from 'lucide-react';
import { useRef, type ReactNode } from 'react';
import type { ExportFormat } from '@/types/export';
import { getFormatOptions } from '@/utils/exportFormats';
import { useFitMenuToViewport } from '@/hooks/useFitMenuToViewport';

interface ScanMoreMenuProps {
  onUploadCSV: () => void;
  isProcessingCSV: boolean;
  onShareFormatSelect: (format: ExportFormat) => void;
  hasItems: boolean;
  onToggleAudio: () => void;
  isAudioEnabled: boolean;
  /** Gets the menu's own button, for the settings panel to give focus back to. */
  onOpenSettings: (opener: HTMLElement | null) => void;
  onClearInventory: () => void;
  /** After a save, the menu button pulses to point at Clear inside it. */
  showClearPulse?: boolean;
  onClearPulseEnd?: () => void;
  /** Phones keep Reconcile and Share in here; wider screens show them as toolbar buttons. */
  includeReconcileAndShare?: boolean;
  /** The list's page size. Given on phones, which have no page size control elsewhere. */
  pageSize?: number;
  onPageSizeChange?: (size: number) => void;
}

const PAGE_SIZES = [10, 30, 100];

function Item({ onClick, disabled, icon, children, danger = false }: {
  onClick: () => void;
  disabled?: boolean;
  icon: ReactNode;
  children: ReactNode;
  danger?: boolean;
}) {
  return (
    <Menu.Item disabled={disabled}>
      {({ active }) => (
        <button
          onClick={onClick}
          disabled={disabled}
          className={`flex w-full items-center gap-3 rounded-md px-3 py-2 text-sm text-left disabled:opacity-50 disabled:cursor-not-allowed ${
            active ? 'bg-gray-100 dark:bg-gray-700' : ''
          } ${danger ? 'text-red-600 dark:text-red-400' : 'text-gray-800 dark:text-gray-100'}`}
        >
          {icon}
          {children}
        </button>
      )}
    </Menu.Item>
  );
}

/** The Scan toolbar's ⋯ menu: the actions used less often than Start and Save. */
export function ScanMoreMenu({
  onUploadCSV,
  isProcessingCSV,
  onShareFormatSelect,
  hasItems,
  onToggleAudio,
  isAudioEnabled,
  onOpenSettings,
  onClearInventory,
  showClearPulse = false,
  onClearPulseEnd,
  includeReconcileAndShare = true,
  pageSize,
  onPageSizeChange,
}: ScanMoreMenuProps) {
  const iconClass = 'w-4 h-4 flex-shrink-0 text-gray-500 dark:text-gray-400';
  const buttonRef = useRef<HTMLButtonElement>(null);
  const fitMenu = useFitMenuToViewport();

  return (
    <Menu as="div" className="relative flex-shrink-0">
      <Menu.Button
        ref={buttonRef}
        aria-label="More actions"
        title="More actions"
        data-testid="scan-more-menu"
        onAnimationEnd={onClearPulseEnd}
        className={`h-9 w-9 md:h-[42px] md:w-[42px] rounded-lg border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-800 hover:bg-gray-50 dark:hover:bg-gray-700 text-gray-700 dark:text-gray-200 flex items-center justify-center transition-colors ${
          showClearPulse ? 'pulse-attention' : ''
        }`}
      >
        <MoreHorizontal className="w-5 h-5" />
      </Menu.Button>

      <Menu.Items ref={fitMenu} className="absolute right-0 mt-2 w-56 overflow-y-auto origin-top-right rounded-lg bg-white dark:bg-gray-800 shadow-lg ring-1 ring-black/5 dark:ring-white/10 focus:outline-none z-50 divide-y divide-gray-100 dark:divide-gray-700">
        {includeReconcileAndShare && (
          <>
            <div className="p-1">
              <Item onClick={onUploadCSV} disabled={isProcessingCSV} icon={<Upload className={iconClass} />}>
                Reconcile with a CSV
              </Item>
            </div>
            <div className="p-1">
              {getFormatOptions().map((option) => {
                const Icon = option.icon;
                return (
                  <Item
                    key={option.id}
                    onClick={() => onShareFormatSelect(option.id)}
                    disabled={!hasItems}
                    icon={<Icon className={iconClass} />}
                  >
                    Share as {option.shortLabel}
                  </Item>
                );
              })}
            </div>
          </>
        )}
        <div className="p-1">
          <Item
            onClick={onToggleAudio}
            icon={isAudioEnabled ? <Volume2 className={iconClass} /> : <VolumeX className={iconClass} />}
          >
            {isAudioEnabled ? 'Mute sound' : 'Turn sound on'}
          </Item>
          <Item onClick={() => onOpenSettings(buttonRef.current)} icon={<Settings className={iconClass} />}>
            Scan settings
          </Item>
        </div>
        {pageSize !== undefined && onPageSizeChange && (
          <div className="p-1">
            {PAGE_SIZES.map((size) => (
              <Item
                key={size}
                onClick={() => onPageSizeChange(size)}
                icon={<Check className={`${iconClass} ${size === pageSize ? '' : 'invisible'}`} />}
              >
                {size} rows per page
              </Item>
            ))}
          </div>
        )}
        <div className="p-1">
          <Item onClick={onClearInventory} danger icon={<Trash2 className="w-4 h-4 flex-shrink-0" />}>
            Clear the list
          </Item>
        </div>
      </Menu.Items>
    </Menu>
  );
}
