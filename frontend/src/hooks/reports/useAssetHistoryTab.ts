import { useState, useEffect, useMemo, useCallback } from 'react';
import { useCurrentLocations } from './useCurrentLocations';
import { useAssetHistory } from './useAssetHistory';
import { formatDuration } from '@/lib/reports/utils';
import { useAssetStore } from '@/stores/assets/assetStore';
import type { AssetHistoryItem } from '@/types/reports';

const PAGE_SIZE = 20;

export interface AssetOption {
  id: number;
  name: string;
  identifier: string;
}

interface AssetHistoryStats {
  locationsVisited: number;
  timeTracked: string;
  currentLocation: string | null;
}

interface UseAssetHistoryTabReturn {
  // Asset selection
  selectedAssetId: number | null;
  setSelectedAssetId: (id: number | null) => void;
  assetOptions: AssetOption[];
  isLoadingAssets: boolean;

  // Date range
  fromDate: string;
  toDate: string;
  setFromDate: (date: string) => void;
  setToDate: (date: string) => void;
  // The same range as the ISO timestamps that go to the API
  fromISO: string;
  toISO: string;

  // Timeline data
  timelineData: AssetHistoryItem[];
  isLoadingTimeline: boolean;
  hasMore: boolean;
  isLoadingMore: boolean;
  handleLoadMore: () => void;

  // Calculated stats
  stats: AssetHistoryStats | null;

  // Selected asset info
  selectedAsset: AssetOption | null;
}

function getDefaultFromDate(): string {
  const d = new Date();
  d.setDate(d.getDate() - 30);
  return d.toISOString().split('T')[0];
}

function getDefaultToDate(): string {
  return new Date().toISOString().split('T')[0];
}

export function useAssetHistoryTab(): UseAssetHistoryTabReturn {
  // Asset selection
  const [selectedAssetId, setSelectedAssetId] = useState<number | null>(null);

  // Date range (YYYY-MM-DD format for native inputs)
  const [fromDate, setFromDate] = useState(getDefaultFromDate);
  const [toDate, setToDate] = useState(getDefaultToDate);

  // Pagination state
  const [offset, setOffset] = useState(0);
  const [accumulatedData, setAccumulatedData] = useState<AssetHistoryItem[]>(
    []
  );
  const [isLoadingMore, setIsLoadingMore] = useState(false);

  // Fetch asset list for dropdown via current-locations (natural keys only).
  // fetchAll pages internally — backend caps a single request at 200.
  const { data: assetsData, isLoading: isLoadingAssets } = useCurrentLocations({
    fetchAll: true,
  });
  const getAssetByIdentifier = useAssetStore((s) => s.getAssetByIdentifier);

  // Transform to AssetOption[] — current-locations now exposes asset_id directly
  // (TRA-556); fall back to the asset store only to enrich with asset.name, which
  // the public report response intentionally omits.
  const assetOptions = useMemo<AssetOption[]>(
    () =>
      assetsData.flatMap((a) => {
        if (a.asset_id == null) return [];
        const enriched = a.asset_external_key
          ? getAssetByIdentifier(a.asset_external_key)
          : null;
        return [
          {
            id: a.asset_id,
            name: enriched?.name ?? a.asset_external_key ?? '',
            identifier: a.asset_external_key ?? '',
          },
        ];
      }),
    [assetsData, getAssetByIdentifier]
  );

  // Memoize history params to prevent infinite refetching
  const historyParams = useMemo(
    () => ({
      limit: PAGE_SIZE,
      offset,
      from: new Date(fromDate).toISOString(),
      to: new Date(toDate + 'T23:59:59').toISOString(),
    }),
    [fromDate, toDate, offset]
  );

  // Fetch timeline data
  const {
    data: historyData,
    totalCount,
    isLoading,
  } = useAssetHistory(selectedAssetId, historyParams);

  // Reset when filters change
  // Keep this before the accumulate effect: data that is already cached arrives
  // in the same render, and a later reset would clear it.
  useEffect(() => {
    setOffset(0);
    setAccumulatedData([]);
  }, [selectedAssetId, fromDate, toDate]);

  // Accumulate data when new data arrives
  useEffect(() => {
    if (historyData && historyData.length > 0) {
      if (offset === 0) {
        setAccumulatedData(historyData);
      } else {
        // Write the page at its offset: a cached page arrives again when it refetches.
        setAccumulatedData((prev) => [...prev.slice(0, offset), ...historyData]);
      }
      setIsLoadingMore(false);
    } else if (historyData && historyData.length === 0 && offset === 0) {
      setAccumulatedData([]);
    }
  }, [historyData, offset]);

  // Calculate stats from accumulated data
  const stats = useMemo<AssetHistoryStats | null>(() => {
    if (accumulatedData.length === 0) return null;

    const uniqueLocations = new Set(
      accumulatedData
        .filter((d) => d.location_external_key)
        .map((d) => d.location_external_key)
    );

    const totalSeconds = accumulatedData.reduce(
      (sum, d) => sum + (d.duration_seconds || 0),
      0
    );

    return {
      locationsVisited: uniqueLocations.size,
      timeTracked: formatDuration(totalSeconds),
      currentLocation: accumulatedData[0]?.location_external_key || null,
    };
  }, [accumulatedData]);

  // Find selected asset info
  const selectedAsset = useMemo<AssetOption | null>(
    () => assetOptions.find((a) => a.id === selectedAssetId) || null,
    [assetOptions, selectedAssetId]
  );

  const handleLoadMore = useCallback(() => {
    setIsLoadingMore(true);
    setOffset((prev) => prev + PAGE_SIZE);
  }, []);

  const hasMore = accumulatedData.length < totalCount;

  return {
    selectedAssetId,
    setSelectedAssetId,
    assetOptions,
    isLoadingAssets,
    fromDate,
    toDate,
    setFromDate,
    setToDate,
    fromISO: historyParams.from,
    toISO: historyParams.to,
    timelineData: accumulatedData,
    isLoadingTimeline: isLoading && offset === 0,
    hasMore,
    isLoadingMore,
    handleLoadMore,
    stats,
    selectedAsset,
  };
}
