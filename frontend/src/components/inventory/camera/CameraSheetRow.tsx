import { Barcode, Box, CheckCircle, Pencil, Target, XCircle, type LucideIcon } from 'lucide-react';
import { NewTagBadge } from '../NewTagBadge';
import type { TagInfo } from '@/stores/tagStore';
import { useTagRowActions } from '@/hooks/inventory/useTagRowActions';

interface CameraSheetRowProps {
  tag: TagInfo;
  hasReconciliation: boolean;
  onAssetUpdated?: () => void;
}

const BADGE = 'inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium flex-shrink-0';

function tile(tag: TagInfo, hasReconciliation: boolean): { Icon: LucideIcon; tone: string } {
  if (hasReconciliation) {
    if (tag.reconciled === true) return { Icon: CheckCircle, tone: 'bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300' };
    if (tag.reconciled === false) return { Icon: XCircle, tone: 'bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300' };
    return { Icon: Box, tone: 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-300' };
  }
  if (tag.assetName) return { Icon: Box, tone: 'bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300' };
  return { Icon: Barcode, tone: 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-300' };
}

/** One read in the phone camera's sheet: a compact version of the Scan list's phone card. */
export function CameraSheetRow({ tag, hasReconciliation, onAssetUpdated }: CameraSheetRowProps) {
  const { openDetails, editOrLink, locate, isResumingSession, modals } = useTagRowActions(tag, onAssetUpdated);
  const { Icon, tone } = tile(tag, hasReconciliation);
  const value = tag.displayEpc || tag.epc;
  const iconButton = 'h-9 w-9 flex items-center justify-center rounded-lg text-gray-500 hover:bg-gray-100 dark:text-gray-400 dark:hover:bg-gray-700 disabled:opacity-50';

  return (
    <>
      <div
        data-testid={`tag-${tag.epc}`}
        data-epc={tag.epc}
        className="flex items-center gap-3 px-4 py-2.5 border-b border-gray-100 dark:border-gray-700 motion-safe:animate-slideIn"
      >
        <div className={`w-10 h-10 rounded-lg flex items-center justify-center flex-shrink-0 ${tone}`}>
          <Icon className="w-5 h-5" aria-hidden="true" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5 min-w-0">
            {tag.assetName ? (
              <button
                type="button"
                onClick={openDetails}
                className="font-medium text-sm text-blue-600 hover:text-blue-800 dark:text-blue-400 dark:hover:text-blue-300 text-left truncate"
              >
                {tag.assetName}
              </button>
            ) : (
              <span className="font-mono text-sm text-gray-900 dark:text-gray-100 truncate">{value}</span>
            )}
            <NewTagBadge firstSeenTime={tag.firstSeenTime} />
          </div>
          <div className="flex items-center gap-1.5 mt-0.5 min-w-0">
            {tag.assetName && (
              <span className="font-mono text-xs text-gray-500 dark:text-gray-400 truncate">{value}</span>
            )}
            {tag.source === 'barcode' && (
              <span className={`${BADGE} bg-amber-100 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300`}>Barcode</span>
            )}
          </div>
        </div>
        {hasReconciliation && (
          <span className={`inline-flex items-center px-2 py-0.5 rounded-full text-[10px] font-medium whitespace-nowrap flex-shrink-0 ${
            tag.reconciled === true ? 'bg-green-100 text-green-800' :
            tag.reconciled === false ? 'bg-red-100 text-red-800' :
            'bg-gray-100 text-gray-700'
          }`}>
            {tag.reconciled === true ? 'Found' : tag.reconciled === false ? 'Missing' : 'Extra'}
          </span>
        )}
        <button
          type="button"
          disabled={isResumingSession}
          onClick={editOrLink}
          aria-label={tag.assetId ? 'Edit asset' : 'Link to an asset'}
          title={tag.assetId ? 'Edit asset' : 'Link to an asset'}
          className={iconButton}
        >
          <Pencil className="w-4 h-4" />
        </button>
        <button type="button" onClick={locate} aria-label="Locate" title="Locate" className={iconButton}>
          <Target className="w-4 h-4" />
        </button>
      </div>
      {modals}
    </>
  );
}
