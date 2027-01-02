import { useCallback, useMemo, useState } from 'react';
import { FileText } from 'lucide-react';
import toast from 'react-hot-toast';
import { EmptyState } from '@/components/shared';
import { ShareButton } from '@/components/ShareButton';
import { ExportModal } from '@/components/export';
import { useAssetHistoryTab, fetchAllAssetHistory } from '@/hooks/reports';
import { useReportHydration } from '@/hooks/reports/useReportHydration';
import { useExport } from '@/hooks/useExport';
import { AssetSelector } from './AssetSelector';
import { DateRangeInputs } from './DateRangeInputs';
import { AssetSummaryCard } from './AssetSummaryCard';
import { MovementTimeline } from './MovementTimeline';
import {
  generateAssetHistoryCSV,
  generateAssetHistoryExcel,
  generateAssetHistoryPDF,
} from '@/utils/export';
import type { ExportFormat, ExportResult } from '@/types/export';
import type { AssetHistoryItem } from '@/types/reports';

export function AssetHistoryTab() {
  const {
    selectedAssetId,
    setSelectedAssetId,
    assetOptions,
    isLoadingAssets,
    fromDate,
    toDate,
    setFromDate,
    setToDate,
    fromISO,
    toISO,
    timelineData,
    isLoadingTimeline,
    hasMore,
    isLoadingMore,
    handleLoadMore,
    stats,
    selectedAsset,
  } = useAssetHistoryTab();

  const { isModalOpen: isExportModalOpen, selectedFormat, openExport, closeExport } = useExport();
  // The export covers every stay in the date range, so it is fetched on click
  // rather than taken from the timeline's loaded pages.
  const [exportRows, setExportRows] = useState<AssetHistoryItem[]>([]);
  // The asset of the click. The selector stays active during the fetch, so
  // the file must not take its name and key from a later selection.
  const [exportAsset, setExportAsset] = useState<typeof selectedAsset>(null);
  const [isPreparingExport, setIsPreparingExport] = useState(false);

  const hydrationIds = useMemo(
    () => ({
      assetIds: selectedAssetId ? [selectedAssetId] : [],
      locationIds: timelineData.map((t) => t.location_id),
    }),
    [selectedAssetId, timelineData]
  );
  const { getLocationName } = useReportHydration(hydrationIds);
  const locationNameOf = useCallback(
    (item: AssetHistoryItem) =>
      getLocationName(item.location_id, item.location_external_key),
    [getLocationName]
  );

  const generateExport = useCallback(
    (format: ExportFormat): ExportResult => {
      const assetName = exportAsset?.name || 'asset';
      const assetKey = exportAsset?.identifier || '';
      const opts = { assetName, assetKey, getLocationName: locationNameOf };
      switch (format) {
        case 'csv':
          return generateAssetHistoryCSV(exportRows, opts);
        case 'xlsx':
          return generateAssetHistoryExcel(exportRows, opts);
        case 'pdf':
          return generateAssetHistoryPDF(exportRows, opts);
        default:
          throw new Error(`Unsupported format: ${format}`);
      }
    },
    [exportRows, exportAsset, locationNameOf]
  );

  const handleExport = useCallback(
    async (format: ExportFormat) => {
      if (selectedAssetId == null) return;
      setIsPreparingExport(true);
      try {
        setExportRows(await fetchAllAssetHistory(selectedAssetId, { from: fromISO, to: toISO }));
        setExportAsset(selectedAsset);
        openExport(format);
      } catch {
        toast.error('Failed to load movement history for export');
      } finally {
        setIsPreparingExport(false);
      }
    },
    [selectedAssetId, selectedAsset, fromISO, toISO, openExport]
  );
  const exportDisabled = !selectedAssetId || timelineData.length === 0 || isPreparingExport;

  return (
    <div className="flex-1 flex flex-col min-h-0">
      {/* Controls Row - all inputs on same line, wraps on mobile */}
      <div className="flex flex-wrap items-end gap-2 md:gap-3 mb-4">
        <AssetSelector
          value={selectedAssetId}
          onChange={setSelectedAssetId}
          assets={assetOptions}
          isLoading={isLoadingAssets}
          className="min-w-[200px] flex-1 md:flex-none md:w-72"
        />
        <DateRangeInputs
          fromDate={fromDate}
          toDate={toDate}
          onFromDateChange={setFromDate}
          onToDateChange={setToDate}
        />
        {/* Share Button - icon only on mobile, full on desktop */}
        <div className="md:hidden">
          <ShareButton
            onFormatSelect={handleExport}
            disabled={exportDisabled}
            iconOnly
          />
        </div>
        <div className="hidden md:block">
          <ShareButton
            onFormatSelect={handleExport}
            disabled={exportDisabled}
          />
        </div>
      </div>

      {/* Results count */}
      {selectedAssetId && !isLoadingTimeline && timelineData.length > 0 && (
        <div className="text-sm text-gray-500 dark:text-gray-400 mb-4">
          Showing {timelineData.length} movement{timelineData.length === 1 ? '' : 's'}
          {hasMore && ' (scroll to load more)'}
        </div>
      )}

      {/* Summary Card - shown when asset selected and has stats */}
      {selectedAsset && stats && (
        <AssetSummaryCard
          assetName={selectedAsset.name}
          assetIdentifier={selectedAsset.identifier}
          locationsVisited={stats.locationsVisited}
          timeTracked={stats.timeTracked}
          currentLocation={stats.currentLocation}
        />
      )}

      {/* Empty state when no asset selected */}
      {!selectedAssetId && (
        <EmptyState
          icon={FileText}
          title="Select an Asset"
          description="Choose an asset from the dropdown above to view its movement history."
          className="flex-1"
        />
      )}

      {/* Timeline card - shown when asset is selected */}
      {selectedAssetId && (
        <div className="flex-1 min-h-0 overflow-auto bg-white dark:bg-gray-800 rounded-lg border border-gray-200 dark:border-gray-700 p-4">
          <h3 className="text-sm font-medium text-gray-700 dark:text-gray-300 mb-4">
            Movement Timeline
          </h3>
          <MovementTimeline
            data={timelineData}
            isLoading={isLoadingTimeline}
            hasMore={hasMore}
            isLoadingMore={isLoadingMore}
            onLoadMore={handleLoadMore}
            getLocationName={locationNameOf}
          />
        </div>
      )}

      {/* Export Modal */}
      <ExportModal
        isOpen={isExportModalOpen}
        onClose={closeExport}
        selectedFormat={selectedFormat}
        itemCount={exportRows.length}
        itemLabel="movements"
        generateExport={generateExport}
        shareTitle={exportAsset ? `${exportAsset.name} History` : 'Asset History'}
      />
    </div>
  );
}
