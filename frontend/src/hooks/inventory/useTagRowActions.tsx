import { useEffect, useState } from 'react';
import { useTagStore, useAssetStore } from '@/stores';
import { AssetDetailsModal } from '@/components/assets/AssetDetailsModal';
import { AssetFormModal } from '@/components/assets/AssetFormModal';
import type { TagInfo } from '@/stores/tagStore';
import { useAuthStore } from '@/stores/authStore';
import { sendToLogin } from '@/utils/authRedirect';

/**
 * What a Scan list item on a phone can do: show its asset, create or edit the
 * asset, and open Locate. `modals` holds the asset popups and must be rendered
 * by the item.
 */
export function useTagRowActions(tag: TagInfo, onAssetUpdated?: () => void) {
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

  const asset = useAssetStore(state =>
    tag.assetId ? state.cache.byId.get(tag.assetId) ?? null : null
  );

  const openDetails = () => setIsModalOpen(true);

  const editOrLink = () => {
    // Creating or editing an asset needs a login.
    if (!useAuthStore.getState().isAuthenticated) return sendToLogin();
    setIsAssetFormOpen(true);
  };

  const locate = () => {
    // Full-width EPC, not displayEpc — see InventoryTableRow (TRA-1108).
    const targetEPC = tag.epc || tag.displayEpc || '';
    useTagStore.getState().selectTag(tag);
    window.location.hash = `#locate?epc=${encodeURIComponent(targetEPC)}`;
  };

  const handleAssetFormClose = (assetCreatedOrUpdated?: boolean) => {
    setIsAssetFormOpen(false);
    if (assetCreatedOrUpdated) {
      setTimeout(() => {
        useTagStore.getState().refreshAssetEnrichment();
        onAssetUpdated?.();
      }, 0);
    }
  };

  const modals = (
    <>
      <AssetDetailsModal
        asset={asset || null}
        isOpen={isModalOpen}
        onClose={() => setIsModalOpen(false)}
      />

      <AssetFormModal
        isOpen={isAssetFormOpen}
        mode={tag.assetId ? 'edit' : 'create'}
        asset={asset ?? undefined}
        onClose={handleAssetFormClose}
        initialTagValue={!tag.assetId ? tag.epc : undefined}
      />
    </>
  );

  return { openDetails, editOrLink, locate, isResumingSession, modals };
}
