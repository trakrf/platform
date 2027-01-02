// ReaderCanaryPanel — what each antenna's canary tag says about it.
//
// A location's own tag, fixed in the field of an antenna mapped to that
// location, is the antenna's canary: while it is read, the whole path from the
// radio to the platform works. Shown apart from AntennaSettingsPanel, which
// needs the reader to answer, because this matters most when it does not.
import { AlertTriangle, CheckCircle2, CircleDashed, HelpCircle, PowerOff, XCircle } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { useReaderCanaries } from '@/hooks/scandevices';
import type { AntennaCanary, CanarySighting, CanaryState } from '@/types/scandevices';

const STYLE: Record<CanaryState, { icon: LucideIcon; row: string; text: string }> = {
  live: {
    icon: CheckCircle2,
    row: 'border-green-300 bg-green-50 dark:border-green-800 dark:bg-green-900/20',
    text: 'text-green-800 dark:text-green-300',
  },
  silent: {
    icon: XCircle,
    row: 'border-red-300 bg-red-50 dark:border-red-700 dark:bg-red-900/30',
    text: 'text-red-800 dark:text-red-200',
  },
  unknown: {
    icon: HelpCircle,
    row: 'border-gray-200 dark:border-gray-700',
    text: 'text-gray-600 dark:text-gray-300',
  },
  none: {
    icon: CircleDashed,
    row: 'border-gray-200 dark:border-gray-700',
    text: 'text-gray-500 dark:text-gray-400',
  },
  off: {
    icon: PowerOff,
    row: 'border-gray-200 opacity-60 dark:border-gray-700',
    text: 'text-gray-500 dark:text-gray-400',
  },
};

export function formatAgo(iso: string, now: number): string {
  const s = Math.max(0, Math.round((now - Date.parse(iso)) / 1000));
  if (s < 60) return `${s} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86400)} d ago`;
}

function lastSeen(s: CanarySighting, now: number): string {
  const rssi = s.rssi != null ? `, ${s.rssi} dBm` : '';
  return `last seen ${formatAgo(s.last_seen_at, now)}${rssi}`;
}

export function canaryText(a: AntennaCanary, now: number): string {
  const seen = a.canary ? lastSeen(a.canary, now) : '';
  switch (a.state) {
    case 'live':
      return `Canary: ${seen}`;
    case 'silent':
      return `Canary silent: ${seen}. Check the antenna, its cable and the tag.`;
    case 'unknown':
      return `Canary: ${seen}. Nothing is arriving from this reader.`;
    case 'off':
      return 'Antenna off';
    case 'none':
      return 'No canary';
  }
}

export function ReaderCanaryPanel({ deviceId }: { deviceId: number }) {
  const { canaries, error, fetchedAt } = useReaderCanaries(deviceId);

  if (error) {
    return (
      <p className="text-sm text-amber-800 dark:text-amber-200">Could not load canary tag state.</p>
    );
  }
  if (!canaries || canaries.antennas.length === 0) return null;

  return (
    <div>
      <h4 className="text-sm font-medium text-gray-700 dark:text-gray-300">Canary tags</h4>
      <p className="mb-2 text-xs text-gray-500 dark:text-gray-400">
        Fix a tag that belongs to an antenna&apos;s location in that antenna&apos;s field. While it
        is read, the antenna and the whole read path work.
      </p>

      {canaries.all_silent && (
        <p
          role="alert"
          className="mb-2 rounded-lg border border-red-300 bg-red-50 px-3 py-2 text-sm text-red-800 dark:border-red-700 dark:bg-red-900/30 dark:text-red-200"
        >
          {canaries.reader_silent_since
            ? 'Nothing is arriving from this reader. Check its power, its network and its connection to the broker.'
            : 'Every canary has stopped. Either the reader has stopped reading, or its reads are not reaching the platform.'}
        </p>
      )}

      <ul className="space-y-2">
        {canaries.antennas.map((a) => {
          const { icon: Icon, row, text } = STYLE[a.state];
          return (
            <li key={a.scan_point_id} className={`rounded-lg border px-3 py-2 text-sm ${row}`}>
              <div className={`flex items-start gap-2 ${text}`}>
                <Icon className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
                <span>
                  <span className="font-bold">Antenna {a.antenna_port}</span>{' '}
                  {canaryText(a, fetchedAt)}
                </span>
              </div>
              {a.mismatches.map((m) => (
                <div
                  key={m.tag_id}
                  className="mt-1 flex items-start gap-2 text-amber-800 dark:text-amber-200"
                >
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
                  <span>
                    Reads the tag of {m.location_name} ({lastSeen(m, fetchedAt)}). This
                    antenna&apos;s location or the tag is wrong.
                  </span>
                </div>
              ))}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
