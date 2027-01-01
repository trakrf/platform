import { Play, Save, Square } from 'lucide-react';
import { useDeviceStore } from '@/stores';
import { PaidGate } from '@/components/entitlement';

const BLOCKED_STATES = ['Disconnected', 'Busy', 'Connecting'];

interface StartStopButtonProps {
  readerState: string;
  /** The phone bar's big round button, in place of the toolbar's. */
  round?: boolean;
}

/** Starts or stops a reader round. The page leaves it out in Camera mode. */
export function StartStopButton({ readerState, round = false }: StartStopButtonProps) {
  const active = useDeviceStore((state) => state.scanButtonActive);
  const toggle = useDeviceStore((state) => state.toggleScanButton);
  const blocked = BLOCKED_STATES.includes(readerState);
  const Icon = active ? Square : Play;
  const color = active ? 'bg-red-600 hover:bg-red-700' : 'bg-blue-600 hover:bg-blue-700';

  if (round) {
    return (
      <button
        onClick={() => toggle()}
        disabled={blocked}
        title={active ? 'Stop Scanning' : 'Start Scanning'}
        // Solid grey when it can't start: it floats over the list, so a faded
        // button would show the rows through it.
        className={`w-20 h-20 short:w-12 short:h-12 short:border-2 rounded-full border-4 border-white dark:border-gray-800 shadow-lg text-white flex flex-col items-center justify-center transition-colors disabled:cursor-not-allowed ${
          blocked ? 'bg-gray-300 dark:bg-gray-600' : color
        } ${active ? 'scan-live-ring' : ''}`}
      >
        <Icon className="w-6 h-6 short:w-5 short:h-5" fill="currentColor" />
        <span className="text-[11px] font-semibold mt-0.5 short:sr-only">{active ? 'Stop' : 'Scan'}</span>
      </button>
    );
  }

  return (
    <button
      onClick={() => toggle()}
      disabled={blocked}
      title={active ? 'Stop Scanning' : 'Start Scanning'}
      className={`h-[42px] px-4 rounded-lg text-sm font-semibold text-white flex items-center gap-1.5 flex-shrink-0 transition-colors disabled:opacity-50 disabled:cursor-not-allowed ${color}`}
    >
      <Icon className="w-4 h-4" fill="currentColor" />
      {active ? 'Stop' : 'Start'}
    </button>
  );
}

interface SaveButtonProps {
  onSave: () => void;
  disabled: boolean;
  isSaving: boolean;
  count: number;
  /** Names the current save state, such as why it is disabled. */
  title: string;
  /** The phone bar's larger version. */
  large?: boolean;
}

/**
 * Save, with the number of assets it will write in its label. The count is what
 * catches a forgotten filter, so it has to be readable before the click, not
 * only in a tooltip.
 */
export function SaveButton({ onSave, disabled, isSaving, count, title, large = false }: SaveButtonProps) {
  return (
    // The phone bar is at the bottom of the screen, so its prompt opens upward.
    <PaidGate
      surface="inventory-save"
      className="flex-shrink-0"
      popoverClassName={large ? 'absolute right-0 bottom-full mb-2' : undefined}
    >
      <button
        onClick={onSave}
        disabled={disabled}
        title={title}
        className={`rounded-lg font-semibold text-white bg-green-600 hover:bg-green-700 shadow-sm flex items-center justify-center gap-1.5 flex-shrink-0 transition-colors disabled:opacity-50 disabled:shadow-none disabled:cursor-not-allowed ${
          large ? 'h-11 px-4 text-sm' : 'h-[42px] px-4 text-sm'
        }`}
      >
        {isSaving ? (
          <span className="w-4 h-4 border-2 border-white border-t-transparent rounded-full animate-spin" />
        ) : (
          <Save className="w-4 h-4" />
        )}
        {isSaving ? 'Saving...' : count > 0 ? `Save ${count}` : 'Save'}
      </button>
    </PaidGate>
  );
}
