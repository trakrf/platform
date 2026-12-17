import { useState, useCallback, useMemo, useRef, useEffect } from 'react';
import { useDeviceStore, useTagStore, useSettingsStore, useAuthStore } from '@/stores';
import { useUIStore } from '@/stores/uiStore';
import { useAssets } from '@/hooks/assets';
import { useLocations } from '@/hooks/locations';
import { ReaderState } from '@/worker/types/reader';
import { Package2, Search } from 'lucide-react';
import toast from 'react-hot-toast';
import { ShareModal } from '@/components/ShareModal';
import type { ExportFormat } from '@/types/export';
import { useInventoryAudio } from '@/hooks/useInventoryAudio';
import { useReconciliation } from '@/hooks/useReconciliation';
import { getAssetReconciliationStats } from '@/utils/reconciliationUtils';
import { useInventorySave } from '@/hooks/inventory/useInventorySave';
import { ConfigurationSpinner } from '@/components/ConfigurationSpinner';
import { useSortableInventory } from '@/hooks/useSortableInventory';
import { usePagination } from '@/hooks/usePagination';
import { BrowserSupportBanner } from '@/components/inventory/BrowserSupportBanner';
import { CameraPanel } from '@/components/inventory/CameraPanel';
import { ProcessingOverlay } from '@/components/loaders/ProcessingOverlay';
import { ErrorBanner } from '@/components/banners/ErrorBanner';
import { InventoryHeader } from '@/components/inventory/InventoryHeader';
import { InventoryStats } from '@/components/inventory/InventoryStats';
import { InventoryTableContent } from '@/components/inventory/InventoryTableContent';
import { InventorySettingsPanel } from '@/components/inventory/InventorySettingsPanel';
import { LocationBar } from '@/components/inventory/LocationBar';
import { latestBarcodeLocation } from '@/utils/barcodeLocation';
import { usePersistedStatusFilters } from '@/hooks/inventory/usePersistedStatusFilters';

export default function InventoryScreen() {
  const [searchTerm, setSearchTerm] = useState('');
  const isAuthenticated = useAuthStore((state) => state.isAuthenticated);
  const [statusFilters, setStatusFilters] = usePersistedStatusFilters(isAuthenticated);
  const [isSettingsPanelOpen, setIsSettingsPanelOpen] = useState(false);
  const [isShareModalOpen, setIsShareModalOpen] = useState(false);
  const [selectedExportFormat, setSelectedExportFormat] = useState<ExportFormat>('csv');
  const [showClearPulse, setShowClearPulse] = useState(false);


  const scrollContainerRef = useRef<HTMLDivElement>(null);

  const readerState = useDeviceStore((state) => state.readerState);
  const scanTabMode = useUIStore((state) => state.scanTabMode);
  // Camera mode reads through the device camera and needs no reader, so the
  // reader spinner, the Bluetooth banner and the trigger hint don't apply
  // (TRA-1333).
  const isCamera = scanTabMode === 'camera';
  const tags = useTagStore((state) => state.tags);
  const clearTags = useTagStore((state) => state.clearTags);
  const sortColumn = useTagStore((state) => state.sortColumn);
  const sortDirection = useTagStore((state) => state.sortDirection);
  const setSortConfig = useTagStore((state) => state.setSortConfig);
  const currentPage = useTagStore((state) => state.currentPage);
  const pageSize = useTagStore((state) => state.pageSize);
  const setCurrentPage = useTagStore((state) => state.setCurrentPage);
  const setPageSize = useTagStore((state) => state.setPageSize);
  const goToNextPage = useTagStore((state) => state.goToNextPage);
  const goToPreviousPage = useTagStore((state) => state.goToPreviousPage);
  const goToFirstPage = useTagStore((state) => state.goToFirstPage);
  const goToLastPage = useTagStore((state) => state.goToLastPage);

  const rfPower = useSettingsStore((state) => state.rfid?.transmitPower ?? 30);
  const setTransmitPower = useSettingsStore((state) => state.setTransmitPower);
  const showLeadingZeros = useSettingsStore((state) => state.showLeadingZeros);
  const setShowLeadingZeros = useSettingsStore((state) => state.setShowLeadingZeros);
  const autoClearOnSave = useSettingsStore((state) => state.autoClearOnSave);
  const setAutoClearOnSave = useSettingsStore((state) => state.setAutoClearOnSave);

  const audio = useInventoryAudio();
  const { error, setError, isProcessingCSV, fileInputRef, handleReconciliationUpload } = useReconciliation();
  const { save, isSaving } = useInventorySave();

  // Load assets for tag enrichment (only when authenticated)
  useAssets({ enabled: isAuthenticated });

  // Load locations for dropdown selection (only when authenticated)
  const { locations } = useLocations({ enabled: isAuthenticated });

  // Re-enrich tags when authenticated and have unenriched tags
  // This handles: page reload while logged in, navigating to inventory after login
  const refreshAssetEnrichment = useTagStore((state) => state.refreshAssetEnrichment);
  useEffect(() => {
    if (isAuthenticated && tags.length > 0) {
      // Check if any tags need enrichment
      const hasUnenriched = tags.some(t => t.assetId === undefined && t.locationId === undefined);
      if (hasUnenriched) {
        refreshAssetEnrichment();
      }
    }
  }, [isAuthenticated, tags.length, refreshAssetEnrichment]);

  // Manual location selection state. A location barcode scan (TRA-1031)
  // also lands here — it behaves like a manual pick but displays as a scan,
  // so track where the current pick came from.
  const [manualLocationId, setManualLocationId] = useState<number | null>(null);
  const [manualLocationSource, setManualLocationSource] = useState<'user' | 'barcode'>('user');

  const handleLocationChange = useCallback((locationId: number | null) => {
    setManualLocationId(locationId);
    setManualLocationSource('user');
  }, []);

  const sortedTags = useSortableInventory(tags, sortColumn, sortDirection);

  // Filter out location tags - they're used for detection, not display
  const displayableTags = useMemo(() => {
    return sortedTags.filter(tag => tag.type !== 'location');
  }, [sortedTags]);

  // TRA-1036: derive from the UNFILTERED set so applying a tile filter can
  // never collapse/restore the reconcile surface mid-session.
  const hasReconciliation = useMemo(
    () => displayableTags.some(tag => tag.reconciled !== null && tag.reconciled !== undefined),
    [displayableTags]
  );

  // Detect location from scanned location tags (strongest RSSI wins)
  const detectedLocation = useMemo(() => {
    const locationTags = tags.filter(t => t.type === 'location');
    if (locationTags.length === 0) return null;

    // Strongest RSSI wins
    const strongest = locationTags.reduce((best, current) =>
      (current.rssi ?? -120) > (best.rssi ?? -120) ? current : best
    );

    if (!strongest.locationId || !strongest.locationName) return null;

    return {
      id: strongest.locationId,
      name: strongest.locationName,
    };
  }, [tags]);

  // Detection method for display
  const detectionMethod = useMemo(() => {
    if (!detectedLocation) return null;
    return 'tag' as const; // Always 'tag' for auto-detected
  }, [detectedLocation]);

  // TRA-819: most-recent-signal-wins. When the scanned-tag detection
  // resolves to a NEW location id that differs from the manual override,
  // drop the manual pick so the bar (and the save flow) follow the scan.
  // The user can still re-pick manually after; until then the scan owns
  // the selection.
  const prevDetectedIdRef = useRef<number | null>(null);
  useEffect(() => {
    const newId = detectedLocation?.id ?? null;
    const prevId = prevDetectedIdRef.current;
    if (
      newId !== null &&
      newId !== prevId &&
      manualLocationId !== null &&
      newId !== manualLocationId
    ) {
      setManualLocationId(null);
    }
    prevDetectedIdRef.current = newId;
  }, [detectedLocation, manualLocationId]);

  // TRA-1031: a scanned location barcode has no RSSI to compete on — treat
  // it as a deliberate pick and set the location selector directly. The ref
  // gates on lastSeenTime so classification re-renders don't re-apply an old
  // scan the user has since manually overridden.
  const lastBarcodeLocationSeenRef = useRef(0);
  useEffect(() => {
    const pick = latestBarcodeLocation(tags);
    if (pick && pick.lastSeenTime > lastBarcodeLocationSeenRef.current) {
      lastBarcodeLocationSeenRef.current = pick.lastSeenTime;
      setManualLocationId(pick.locationId);
      setManualLocationSource('barcode');
    }
  }, [tags]);

  // Resolved location = manual override OR detected
  // Includes identifier for the natural-key save API (TRA-533)
  const resolvedLocation = useMemo(() => {
    const locationId = manualLocationId ?? detectedLocation?.id ?? null;
    if (!locationId) return null;
    const location = locations.find(l => l.id === locationId);
    if (!location) return null;
    return { id: location.id, name: location.name, external_key: location.external_key };
  }, [manualLocationId, detectedLocation, locations]);

  // Display detection method
  const displayDetectionMethod = useMemo(() => {
    if (manualLocationId) {
      return manualLocationSource === 'barcode' ? ('barcode' as const) : ('manual' as const);
    }
    return detectionMethod;
  }, [manualLocationId, manualLocationSource, detectionMethod]);

  // TRA-1036: search and tile filters split into two stages because the
  // stat tiles narrow with search but NOT with tile filters — clicking a
  // tile must not shrink the other tiles' counts.
  const searchedTags = useMemo(() => {
    if (!searchTerm) return displayableTags;
    return displayableTags.filter(tag =>
      (tag.displayEpc || tag.epc).toLowerCase().includes(searchTerm.toLowerCase())
    );
  }, [displayableTags, searchTerm]);

  const filteredTags = useMemo(() => {
    return searchedTags.filter(tag => {
      // Multi-select: empty set = show all, otherwise OR logic
      return statusFilters.size === 0 ||
        (statusFilters.has('Found') && tag.reconciled === true) ||
        (statusFilters.has('Missing') && tag.reconciled === false) ||
        (statusFilters.has('Not Listed') && (tag.reconciled === null || tag.reconciled === undefined)) ||
        (statusFilters.has('Assets') && tag.type === 'asset' && !!tag.assetIdentifier);
    });
  }, [searchedTags, statusFilters]);

  // TRA-1038: the save manifest IS the visible list. Derived from
  // `filteredTags` (all pages — pagination is presentation only), so search
  // and tile filters stage what Save commits instead of silently writing rows
  // the user filtered away.
  //
  // Two invariants ride along:
  //   - Recon-only rows (`source === 'reconciliation'`: on the CSV, never
  //     physically scanned) NEVER save, under any filter state. The guard is
  //     explicit rather than relying on the fact that `mergeReconciliationTags`
  //     currently stubs them as `type: 'unknown'` — asset enrichment must not
  //     be able to promote a Missing row into a location assignment.
  //   - Multiple tags can point to the same asset (multi-tag asset support),
  //     so identifiers dedup: one save row per asset, not per tag. The backend
  //     validates with a semi-join against the input length, so a duplicate
  //     turns into a false 403. (TRA-812)
  const saveableAssetIdentifiers = useMemo(() => {
    const seen = new Set<string>();
    for (const t of filteredTags) {
      if (t.source === 'reconciliation') continue;
      if (t.type === 'asset' && t.assetIdentifier) seen.add(t.assetIdentifier);
    }
    return Array.from(seen);
  }, [filteredTags]);

  const saveableCount = saveableAssetIdentifiers.length;

  useEffect(() => {
    setCurrentPage(1);
  }, [searchTerm, statusFilters, setCurrentPage]);

  const { paginatedTags, startIndex, endIndex } = usePagination(filteredTags, currentPage, pageSize);

  // TRA-1036: tile counts narrow with search but not with tile filters —
  // clicking a filter tile must not shrink the other tiles.
  const stats = useMemo(() => {
    if (hasReconciliation) {
      // Asset-level stats: group by assetIdentifier, Found if ANY tag found
      const reconItems = searchedTags
        .filter(t => t.reconciled !== null && t.reconciled !== undefined)
        .map(t => ({
          epc: t.epc,
          assetIdentifier: t.assetIdentifier,
          found: t.reconciled === true,
          count: t.count,
        }));
      const assetStats = getAssetReconciliationStats(reconItems);
      const notListed = searchedTags.filter(t =>
        t.reconciled === null || t.reconciled === undefined
      ).length;

      return {
        total: searchedTags.length,
        totalScanned: searchedTags.filter(t => t.source !== 'reconciliation').length,
        found: assetStats.foundAssets,
        missing: assetStats.missingAssets,
        notListed,
        hasReconciliation,
        saveable: saveableCount,
      };
    }

    return {
      total: searchedTags.length,
      totalScanned: searchedTags.length,
      found: 0,
      missing: 0,
      notListed: searchedTags.length,
      hasReconciliation: false,
      saveable: saveableCount,
    };
  }, [searchedTags, saveableCount, hasReconciliation]);

  // TRA-1036: the Status column disappears with the list; don't let the
  // invisible reconciled sort silently drive row order.
  useEffect(() => {
    if (!hasReconciliation && sortColumn === 'reconciled') {
      setSortConfig('timestamp', 'desc');
    }
  }, [hasReconciliation, sortColumn, setSortConfig]);

  const handleSort = useCallback((column: string) => {
    if (sortColumn !== column) {
      setSortConfig(column, 'asc');
    } else if (sortDirection === 'asc') {
      setSortConfig(column, 'desc');
    } else {
      setSortConfig('timestamp', 'desc');
    }
  }, [sortColumn, sortDirection, setSortConfig]);

  const handleClearInventory = useCallback(() => {
    clearTags();
    setError(null);
    // Clear resets the location selection too: the manual/barcode pick and
    // its scan gate, so a re-scan of the same location barcode re-applies.
    setManualLocationId(null);
    setManualLocationSource('user');
    lastBarcodeLocationSeenRef.current = 0;
  }, [clearTags, setError]);

  const handleToggleFilter = useCallback((filter: string) => {
    setStatusFilters(prev => {
      const next = new Set(prev);
      if (next.has(filter)) {
        next.delete(filter);
      } else {
        next.add(filter);
      }
      return next;
    });
  }, []);

  const handleClearFilters = useCallback(() => {
    setStatusFilters(new Set());
  }, []);

  const handleSave = useCallback(async () => {
    if (!isAuthenticated) {
      // Save current route for redirect after login (same pattern as SignedOutUpsell)
      sessionStorage.setItem('redirectAfterLogin', 'scan');
      window.location.hash = '#login';
      return;
    }

    if (!resolvedLocation) return;

    // WYSIWYG: what the filtered view lists is exactly what gets written.
    // See `saveableAssetIdentifiers` for the dedup + recon-only invariants.
    if (saveableAssetIdentifiers.length === 0) return;

    try {
      await save({
        location_identifier: resolvedLocation.external_key,
        asset_identifiers: saveableAssetIdentifiers,
      });
      if (autoClearOnSave) {
        // Brief delay so the success toast is readable before tags disappear
        setTimeout(() => {
          clearTags();
        }, 1500);
      } else {
        setShowClearPulse(true);
      }
    } catch {
      // Error handling is done in the hook with toast
    }
  }, [isAuthenticated, resolvedLocation, saveableAssetIdentifiers, save, autoClearOnSave, clearTags]);

  // TRA-1038: with the manifest tied to the view, an empty save set is now a
  // routine state (Missing-only filter, search that matches no asset). The
  // tooltip has to name the real reason instead of always blaming the
  // location picker.
  const saveTitle = useMemo(() => {
    if (!isAuthenticated) return 'Log in to save scans';
    if (!resolvedLocation) return 'Select a location first';
    if (saveableCount === 0) return 'Nothing in view to save';
    return `Save ${saveableCount} assets`;
  }, [isAuthenticated, resolvedLocation, saveableCount]);

  const handleReconcileUpload = useCallback(() => {
    if (!isAuthenticated) {
      toast('Reconciliation is a paid feature. Log in to start your free trial.');
      return;
    }
    fileInputRef.current?.click();
  }, [isAuthenticated, fileInputRef]);

  return (
    <div className="h-full flex flex-col p-2 md:p-3 space-y-2">
      {!isCamera && (
        <ConfigurationSpinner readerState={readerState} mode={scanTabMode === 'barcode' ? 'Barcode' : 'RFID'} />
      )}
      {!isCamera && <BrowserSupportBanner />}

      <input
        ref={fileInputRef}
        type="file"
        accept=".csv"
        className="hidden"
        onChange={handleReconciliationUpload}
        disabled={isProcessingCSV}
      />

      <ProcessingOverlay isProcessing={isProcessingCSV} message="Processing CSV..." />
      <ErrorBanner error={error} />

      <div className="bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700 rounded-lg flex-1 flex flex-col min-h-0">
        <InventoryHeader
          filteredCount={filteredTags.length}
          totalCount={displayableTags.length}
          searchTerm={searchTerm}
          onSearchChange={setSearchTerm}
          onUploadCSV={handleReconcileUpload}
          onClearInventory={handleClearInventory}
          onToggleAudio={audio.toggleSound}
          isAudioEnabled={audio.isEnabled}
          isProcessingCSV={isProcessingCSV}
          onShareFormatSelect={(format) => {
            setSelectedExportFormat(format);
            setIsShareModalOpen(true);
          }}
          hasItems={filteredTags.length > 0}
          readerState={readerState}
          onSave={handleSave}
          // Saving an asset's location is firmly behind the paywall: an
          // anonymous user may read tags and locate, but has no access to asset
          // data at all and so none to asset-location data either. Disabled
          // unconditionally when logged out, rather than only when the list
          // happens to be empty — the old form left the control enabled for an
          // anonymous user with tags, and read as though a save were possible.
          // `PaidGate` already renders it inert; this states the rule where the
          // rule lives instead of leaving it to the wrapper (TRA-948).
          isSaveDisabled={!isAuthenticated || !resolvedLocation || saveableCount === 0 || isSaving}
          isSaving={isSaving}
          saveableCount={saveableCount}
          saveTitle={saveTitle}
          showClearPulse={showClearPulse}
          onClearPulseEnd={() => setShowClearPulse(false)}
        />
        <LocationBar
          detectedLocation={detectedLocation}
          detectionMethod={displayDetectionMethod}
          selectedLocationId={manualLocationId}
          onLocationChange={handleLocationChange}
          locations={locations}
          isAuthenticated={isAuthenticated}
        />

        {isCamera && (
          <div className="px-4 md:px-6 pt-3">
            <CameraPanel muted={!audio.isEnabled} />
          </div>
        )}

        {tags.length === 0 ? (
          <div className="flex-1 flex items-center justify-center p-12">
            <div className="text-center">
              <div className="w-16 h-16 bg-gray-100 dark:bg-gray-700 rounded-lg flex items-center justify-center mx-auto mb-4">
                <Package2 className="w-8 h-8 text-gray-400 dark:text-gray-500" />
              </div>
              <h3 className="text-lg font-semibold text-gray-900 dark:text-gray-100 mb-2">
                {readerState === ReaderState.SCANNING ? 'Searching for items...' : 'No items scanned'}
              </h3>
              <p className="text-gray-500 dark:text-gray-400">
                {isCamera
                  ? 'Barcodes read by the camera will appear here'
                  : readerState === ReaderState.SCANNING
                    ? 'Scan in progress, items will appear here'
                    : 'Press and hold trigger button to start scanning'}
              </p>
            </div>
          </div>
        ) : filteredTags.length === 0 ? (
          <div className="flex-1 flex items-center justify-center p-12">
            <div className="text-center">
              <div className="w-16 h-16 bg-gray-100 dark:bg-gray-700 rounded-lg flex items-center justify-center mx-auto mb-4">
                <Search className="w-8 h-8 text-gray-400 dark:text-gray-500" />
              </div>
              <h3 className="text-lg font-semibold text-gray-900 dark:text-gray-100 mb-2">
                No items match your filters
              </h3>
              <p className="text-gray-500 dark:text-gray-400">
                Try adjusting your search or status filter
              </p>
            </div>
          </div>
        ) : (
          <InventoryTableContent
            tags={tags}
            paginatedTags={paginatedTags}
            filteredTags={filteredTags}
            sortColumn={sortColumn}
            sortDirection={sortDirection}
            onSort={handleSort}
            currentPage={currentPage}
            pageSize={pageSize}
            startIndex={startIndex}
            endIndex={endIndex}
            onPageChange={setCurrentPage}
            onNext={goToNextPage}
            onPrevious={goToPreviousPage}
            onFirstPage={goToFirstPage}
            onLastPage={goToLastPage}
            onPageSizeChange={setPageSize}
            scrollContainerRef={scrollContainerRef}
            hasReconciliation={hasReconciliation}
            onAssetUpdated={() => {
              // Asset enrichment runs automatically via worker/inventory subsystem
              console.log('[InventoryScreen] Asset updated, enrichment will refresh');
            }}
          />
        )}
      </div>

      <InventoryStats
        stats={stats}
        activeFilters={statusFilters}
        onToggleFilter={handleToggleFilter}
        onClearFilters={handleClearFilters}
      />

      <InventorySettingsPanel
        isOpen={isSettingsPanelOpen}
        onToggle={() => setIsSettingsPanelOpen(!isSettingsPanelOpen)}
        rfPower={rfPower}
        onRfPowerChange={setTransmitPower}
        showLeadingZeros={showLeadingZeros}
        onShowLeadingZerosChange={setShowLeadingZeros}
        autoClearOnSave={autoClearOnSave}
        onAutoClearOnSaveChange={setAutoClearOnSave}
      />

      <ShareModal
        isOpen={isShareModalOpen}
        onClose={() => setIsShareModalOpen(false)}
        tags={filteredTags}
        reconciliationList={tags.some(t => t.reconciled !== undefined) ? tags.filter(t => t.reconciled !== null).map(t => t.displayEpc || t.epc) : null}
        selectedFormat={selectedExportFormat}
      />
    </div>
  );
}
