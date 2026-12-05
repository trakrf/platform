// ReaderPowerPanel — cleanly reboot or power off a fixed reader from the app.
// A clean reboot is the remote fix for a wedged reader; a clean
// shutdown comes before planned power work, and needs someone on site to undo.

import { useState } from 'react';
import { ConfirmModal } from '@/components/shared';
import { useReaderPower, useReaderSoftware } from '@/hooks/scandevices';
import type { ReaderPowerAction } from '@/types/scandevices';

interface ReaderPowerPanelProps {
  deviceId: number;
}

const CONFIRM: Record<ReaderPowerAction, { title: string; message: string; confirmText: string }> =
  {
    reboot: {
      title: 'Reboot reader',
      message:
        'Reboot this reader? It stops reading and goes offline, then reconnects on its own. That can take several minutes.',
      confirmText: 'Reboot',
    },
    shutdown: {
      title: 'Shut down reader',
      message:
        'Power off this reader? It stays off until someone on site unplugs its power and plugs it back in. Nothing is read until then. Use this before planned power work, not to fix a problem: reboot for that.',
      confirmText: 'Shut down',
    },
  };

function errorText(err: unknown): string | null {
  if (!err) return null;
  const e = err as { response?: { status?: number; data?: { error?: { detail?: string } } } };
  const status = e.response?.status;
  const detail = e.response?.data?.error?.detail;
  if (status === 409 && detail) return `The reader refused: ${detail}`;
  if (status === 402) return 'Rebooting or shutting down a reader needs an active subscription.';
  if (status === 403) return 'Only an org admin can reboot or shut down a reader.';
  if (status === 503) return 'Reader control is not available on this server.';
  if (status === 504) return 'No reply from the reader. It may already be going down.';
  if (status && status < 500 && detail) return detail;
  return 'Could not reach the reader. Is it online?';
}

export function ReaderPowerPanel({ deviceId }: ReaderPowerPanelProps) {
  const { software } = useReaderSoftware(deviceId);
  const { power, isPending, error, sent } = useReaderPower(deviceId);
  const [confirming, setConfirming] = useState<ReaderPowerAction | null>(null);

  if (!software?.supports_reboot && !software?.supports_shutdown) return null;

  // Not locked after an ack: a reader back from a reboot can need another, and
  // one still going down refuses (409) on its own.
  const busy = isPending;
  const failed = errorText(error);
  const button = 'rounded px-3 py-1.5 disabled:opacity-50';

  return (
    <div className="rounded-lg border border-gray-200 dark:border-gray-700 px-4 py-3 text-sm">
      <div className="flex items-center justify-between gap-3">
        <span className="font-medium text-gray-700 dark:text-gray-300">Reader power</span>
        <div className="flex gap-2">
          {software.supports_reboot && (
            <button
              type="button"
              onClick={() => setConfirming('reboot')}
              disabled={busy}
              className={`${button} border border-gray-300 dark:border-gray-600 text-gray-800 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-gray-800`}
            >
              Reboot
            </button>
          )}
          {software.supports_shutdown && (
            <button
              type="button"
              onClick={() => setConfirming('shutdown')}
              disabled={busy}
              className={`${button} bg-red-600 text-white hover:bg-red-700`}
            >
              Shut down
            </button>
          )}
        </div>
      </div>

      {failed && !sent && <p className="mt-2 text-xs text-red-600 dark:text-red-400">{failed}</p>}
      {sent === 'reboot' && (
        <p className="mt-2 text-xs text-blue-600 dark:text-blue-300">
          Rebooting. The reader reconnects on its own, usually within a few minutes.
        </p>
      )}
      {sent === 'shutdown' && (
        <p className="mt-2 text-xs text-amber-700 dark:text-amber-300">
          Shutting down. To bring it back, power-cycle it on site.
        </p>
      )}

      {confirming && (
        <ConfirmModal
          isOpen
          {...CONFIRM[confirming]}
          onConfirm={() => {
            const action = confirming;
            setConfirming(null);
            void power(action);
          }}
          onCancel={() => setConfirming(null)}
        />
      )}
    </div>
  );
}
