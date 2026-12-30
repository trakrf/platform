import type { LucideIcon } from 'lucide-react';
import { BarChart3, Box, CheckCircle, PlusCircle, XCircle } from 'lucide-react';

interface InventoryStatsProps {
  stats: {
    found: number;
    missing: number;
    notListed: number;
    totalScanned: number;
    hasReconciliation: boolean;
    saveable: number;
  };
  activeFilters: Set<string>;
  onToggleFilter: (filter: string) => void;
  onClearFilters: () => void;
}

type Tone = 'blue' | 'purple' | 'green' | 'red' | 'gray';

// The Assets screen's StatCard colors, plus a ring for the pressed tile.
const TONES: Record<Tone, { idle: string; pressed: string; icon: string; text: string; sub: string }> = {
  blue: {
    idle: 'bg-blue-50 border-blue-200 dark:bg-blue-900/20 dark:border-blue-800',
    pressed: 'bg-blue-50 border-blue-500 ring-1 ring-blue-500 dark:bg-blue-900/30',
    icon: 'text-blue-600', text: 'text-blue-800 dark:text-blue-200', sub: 'text-blue-600 dark:text-blue-400',
  },
  purple: {
    idle: 'bg-purple-50 border-purple-200 dark:bg-purple-900/20 dark:border-purple-800',
    pressed: 'bg-purple-50 border-purple-500 ring-1 ring-purple-500 dark:bg-purple-900/30',
    icon: 'text-purple-600', text: 'text-purple-800 dark:text-purple-200', sub: 'text-purple-600 dark:text-purple-400',
  },
  green: {
    idle: 'bg-green-50 border-green-200 dark:bg-green-900/20 dark:border-green-800',
    pressed: 'bg-green-50 border-green-500 ring-1 ring-green-500 dark:bg-green-900/30',
    icon: 'text-green-600', text: 'text-green-800 dark:text-green-200', sub: 'text-green-600 dark:text-green-400',
  },
  red: {
    idle: 'bg-red-50 border-red-200 dark:bg-red-900/20 dark:border-red-800',
    pressed: 'bg-red-50 border-red-500 ring-1 ring-red-500 dark:bg-red-900/30',
    icon: 'text-red-600', text: 'text-red-800 dark:text-red-200', sub: 'text-red-600 dark:text-red-400',
  },
  gray: {
    idle: 'bg-gray-50 border-gray-200 dark:bg-gray-900/20 dark:border-gray-700',
    pressed: 'bg-gray-100 border-gray-500 ring-1 ring-gray-500 dark:bg-gray-700',
    icon: 'text-gray-600', text: 'text-gray-800 dark:text-gray-200', sub: 'text-gray-600 dark:text-gray-400',
  },
};

interface Tile {
  label: string;
  subtitle: string;
  icon: LucideIcon;
  tone: Tone;
  count: number;
  pressed: boolean;
  onClick: () => void;
  /** All and Assets step aside on a phone while a CSV is loaded, so the three reconcile tiles fit. */
  wideOnly?: boolean;
}

/**
 * The counts, as tiles that also filter the list. "All reads" clears the
 * filters; the others toggle theirs. Two tiles normally, five with a
 * reconciliation CSV (three on a phone).
 */
export function InventoryStats({ stats, activeFilters, onToggleFilter, onClearFilters }: InventoryStatsProps) {
  const reconciling = stats.hasReconciliation;
  const filterTile = (label: string, filter: string, count: number, subtitle: string, icon: LucideIcon, tone: Tone, wideOnly = false): Tile => ({
    label, subtitle, icon, tone, count, wideOnly,
    pressed: activeFilters.has(filter),
    onClick: () => onToggleFilter(filter),
  });

  const tiles: Tile[] = [
    {
      label: 'All reads', subtitle: 'Every tag read', icon: BarChart3, tone: 'blue', count: stats.totalScanned,
      pressed: activeFilters.size === 0, onClick: onClearFilters, wideOnly: reconciling,
    },
    filterTile('Assets', 'Assets', stats.saveable, 'Matched to an asset', Box, 'purple', reconciling),
  ];
  if (reconciling) {
    tiles.push(
      filterTile('Found', 'Found', stats.found, 'On the CSV, read', CheckCircle, 'green'),
      filterTile('Missing', 'Missing', stats.missing, 'On the CSV, not read', XCircle, 'red'),
      filterTile('Extra', 'Not Listed', stats.notListed, 'Read, not on the CSV', PlusCircle, 'gray'),
    );
  }

  const shown = tiles.filter((tile) => tile.pressed && tile.label !== 'All reads').map((tile) => tile.label);

  return (
    <div>
      <div className={`grid gap-2 md:gap-3 ${reconciling ? 'grid-cols-3 md:grid-cols-5' : 'grid-cols-2'}`}>
        {tiles.map((tile) => {
          const tone = TONES[tile.tone];
          const Icon = tile.icon;
          return (
            <button
              key={tile.label}
              onClick={tile.onClick}
              aria-pressed={tile.pressed}
              title={tile.subtitle}
              className={`${tile.wideOnly ? 'hidden md:block' : ''} min-w-0 text-left border rounded-lg p-2 md:p-3 transition-colors hover:brightness-[0.98] ${
                tile.pressed ? tone.pressed : tone.idle
              }`}
            >
              <span className={`flex items-center gap-1.5 text-xs md:text-sm font-semibold ${tone.text}`}>
                <Icon className={`w-3.5 h-3.5 md:w-4 md:h-4 flex-shrink-0 ${tone.icon}`} />
                <span className="truncate">{tile.label}</span>
              </span>
              <span className={`block text-xl md:text-2xl font-bold tabular-nums ${tone.text}`}>{tile.count}</span>
              <span className={`hidden md:block text-xs truncate ${tone.sub}`}>{tile.subtitle}</span>
            </button>
          );
        })}
      </div>
      {reconciling && shown.length > 0 && (
        // All reads is hidden on phones while reconciling, and so is Assets: this
        // is the way back from any filter there, including a remembered one.
        <div className="md:hidden mt-1.5 px-1 flex items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
          <span>
            Showing <b className="text-gray-700 dark:text-gray-200">{shown.join(' + ')}</b>
          </span>
          <button onClick={onClearFilters} className="font-medium text-blue-600 dark:text-blue-400 hover:underline">
            Show all
          </button>
        </div>
      )}
    </div>
  );
}
