import { useEffect, useState } from 'react';
import { CheckCircle, XCircle, Target, Pencil, Link2 } from 'lucide-react';
import { NewTagBadge } from './NewTagBadge';
import { SignalStrengthIndicator } from '@/components/SignalStrengthIndicator';
import { useTagStore, useAssetStore } from '@/stores';
import { AssetDetailsModal } from '@/components/assets/AssetDetailsModal';
import { AssetFormModal } from '@/components/assets/AssetFormModal';
import type { TagInfo } from '@/stores/tagStore';
import { useAuthStore } from '@/stores/authStore';
import { sendToLogin } from '@/utils/authRedirect';

interface InventoryTableRowProps {
  tag: TagInfo;
  hasReconciliation: boolean;
  onAssetUpdated?: () => void;
}

export function InventoryTableRow({ tag, hasReconciliation, onAssetUpdated }: InventoryTableRowProps) {
  const [isModalOpen, setIsModalOpen] = useState(false);
  const [isAssetFormOpen, setIsAssetFormOpen] = useState(false);
  // While a stored session is resuming, whether the user is logged in is not
  // known yet: asset buttons wait instead of sending them to log in.
  const isResumingSession = useAuthStore((state) => state.isResumingSession);

  // The form writes org data: it closes when the session ends.
  useEffect(
    () => useAuthStore.subscribe((state) => {
      if (!state.isAuthenticated) setIsAssetFormOpen(false);
    }),
    []
  );
  const [isHovering, setIsHovering] = useState(false);

  // Use reactive Zustand selector to re-render when asset is loaded
  // Access cache.byId directly to get stable reference
  const asset = useAssetStore(state =>
    tag.assetId ? state.cache.byId.get(tag.assetId) ?? null : null
  );

  const handleAssetClick = (e: React.MouseEvent) => {
    e.preventDefault();
    setIsModalOpen(true);
  };

  const handleAssetFormClose = (assetCreatedOrUpdated?: boolean) => {
    setIsAssetFormOpen(false);
    if (assetCreatedOrUpdated) {
      // Immediately refresh tag enrichment to update UI
      // Use setTimeout to break the render cycle and avoid infinite loop
      setTimeout(() => {
        useTagStore.getState().refreshAssetEnrichment();
        onAssetUpdated?.();
      }, 0);
    }
  };

  return (
    <>
      <div
        className="px-4 lg:px-6 py-4 flex items-center border-b border-gray-100 dark:border-gray-700 hover:bg-gray-50 dark:hover:bg-gray-700"
      >
        {hasReconciliation && (
          <div className="w-24 lg:w-32 flex-shrink-0">
            <span className={`inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium ${
              tag.reconciled === true ? 'bg-green-100 text-green-800' :
              tag.reconciled === false ? 'bg-red-100 text-red-800' :
              'bg-gray-100 text-gray-700'
            }`}>
              {tag.reconciled === true ? (
                <><CheckCircle className="w-3 h-3 mr-1" /> Found</>
              ) : tag.reconciled === false ? (
                <><XCircle className="w-3 h-3 mr-1" /> Missing</>
              ) : (
                <>Extra</>
              )}
            </span>
          </div>
        )}

        <div className="flex-1 min-w-0 relative">
          {tag.assetName ? (
            <>
              <div
                className="relative inline-block"
                onMouseEnter={() => setIsHovering(true)}
                onMouseLeave={() => setIsHovering(false)}
              >
                <button
                  onClick={handleAssetClick}
                  className="font-medium text-sm text-blue-600 hover:text-blue-800 dark:text-blue-400 dark:hover:text-blue-300 text-left"
                >
                  {tag.assetName}
                </button>

                {isHovering && asset && (
                  <div className="absolute left-0 top-full mt-1 z-10 bg-gray-900 dark:bg-gray-700 text-white text-xs rounded-lg shadow-lg p-3 min-w-[250px] pointer-events-none">
                    <div className="space-y-1">
                      <div><span className="font-semibold">Asset ID:</span> {asset.external_key}</div>
                      {asset.description && (
                        <div><span className="font-semibold">Description:</span> {asset.description}</div>
                      )}
                    </div>
                    <div className="text-xs text-gray-400 mt-2">Click to view full details</div>
                  </div>
                )}
              </div>
              <div className="flex items-center gap-1.5 mt-0.5">
                <span className="font-mono text-xs text-gray-500 dark:text-gray-400 break-all">
                  {tag.displayEpc || tag.epc}
                </span>
                {tag.source === 'barcode' && (
                  <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium bg-amber-100 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300 flex-shrink-0">
                    Barcode
                  </span>
                )}
                <NewTagBadge firstSeenTime={tag.firstSeenTime} />
                <button
                  disabled={isResumingSession}
                  onClick={(e) => {
                    e.preventDefault();
                    if (!useAuthStore.getState().isAuthenticated) return sendToLogin();
                    setIsAssetFormOpen(true);
                  }}
                  className="text-blue-500 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 transition-colors"
                  title="Edit linked asset"
                >
                  <Link2 className="w-3.5 h-3.5" />
                </button>
              </div>
            </>
          ) : (
            <div className="flex items-center gap-1.5">
              <div className="font-mono text-sm text-gray-900 dark:text-gray-100 break-all">{tag.displayEpc || tag.epc}</div>
              {tag.source === 'barcode' && (
                <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium bg-amber-100 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300 flex-shrink-0">
                  Barcode
                </span>
              )}
              <NewTagBadge firstSeenTime={tag.firstSeenTime} />
            </div>
          )}
        </div>

      <div className="w-24 lg:w-32 flex-shrink-0 flex items-center justify-center">
        {tag.rssi !== undefined ? (
          <div className="flex items-center space-x-2">
            <SignalStrengthIndicator rssi={tag.rssi} />
            <span className="text-sm text-gray-700 dark:text-gray-300">{Math.round(tag.rssi)} dBm</span>
          </div>
        ) : (
          <span className="text-sm text-gray-400 dark:text-gray-500">-</span>
        )}
      </div>

      <div className="w-20 flex-shrink-0 text-center">
        <span className="text-sm font-medium text-gray-900 dark:text-gray-100">
          {tag.count}
        </span>
      </div>

      <div className="w-28 lg:w-40 flex-shrink-0 text-center text-sm text-gray-500 dark:text-gray-400">
        {tag.timestamp ?
          new Date(tag.timestamp).toLocaleTimeString() :
          'Not scanned'
        }
      </div>

      <div className="w-28 lg:w-32 flex-shrink-0 flex items-center justify-center gap-1">
        <button
          disabled={isResumingSession}
          onClick={(e) => {
            e.preventDefault();
            // Creating or editing an asset needs a login.
            if (!useAuthStore.getState().isAuthenticated) return sendToLogin();
            setIsAssetFormOpen(true);
          }}
          className="inline-flex items-center justify-center p-2 text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 hover:bg-gray-200 dark:hover:bg-gray-700 rounded-lg transition-colors"
          title={tag.assetId ? 'Edit Asset' : 'Create Asset'}
        >
          <Pencil className="w-4 h-4" />
        </button>
        <button
          data-testid="locate-button"
          onClick={() => {
            useTagStore.getState().selectTag(tag);
            // Full-width EPC, not displayEpc (TRA-1108). The tag mask builder
            // pads a deep-linked value back out to 96 bits, which reverses the
            // leading-zero stripping for a 96-bit EPC but lands on entirely
            // the wrong 96 bits for a 128-bit one.
            const targetEPC = tag.epc || tag.displayEpc || '';
            window.location.hash = `#locate?epc=${encodeURIComponent(targetEPC)}`;
          }}
          className="text-blue-600 hover:text-blue-800 text-sm font-medium flex items-center justify-center"
        >
          <Target className="w-4 h-4 mr-1" />
          Locate
        </button>
      </div>
    </div>

    <AssetDetailsModal
      asset={asset || null}
      isOpen={isModalOpen}
      onClose={() => setIsModalOpen(false)}
    />

    {/* Asset Create/Edit Modal */}
    <AssetFormModal
      isOpen={isAssetFormOpen}
      mode={tag.assetId ? 'edit' : 'create'}
      asset={asset ?? undefined}
      onClose={handleAssetFormClose}
      initialTagValue={!tag.assetId ? tag.epc : undefined}
    />
  </>
  );
}