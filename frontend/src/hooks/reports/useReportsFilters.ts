import { useState, useMemo, useCallback } from 'react';
import { useLocations } from '@/hooks/locations/useLocations';
import { useCurrentLocations, fetchAllPages } from './useCurrentLocations';
import { useDebounce } from '@/hooks/useDebounce';
import { timeRangeBounds, type TimeRangeFilter } from '@/lib/reports/utils';
import type { CurrentLocationItem } from '@/types/reports';
import type { Location } from '@/types/locations';

interface UseReportsFiltersProps {
  pageSize: number;
  currentPage: number;
}

interface UseReportsFiltersReturn {
  // Filter state
  selectedLocationId: number | null;
  setSelectedLocationId: (id: number | null) => void;
  selectedTimeRange: TimeRangeFilter;
  setSelectedTimeRange: (range: TimeRangeFilter) => void;
  search: string;
  setSearch: (search: string) => void;

  // Location data for dropdown
  locations: Location[];
  isLoadingLocations: boolean;

  // Filtered results
  filteredData: CurrentLocationItem[];
  totalCount: number;
  isLoading: boolean;
  error: Error | null;
  // Every row that matches the active filters, newest first (for the export)
  fetchAllFiltered: () => Promise<CurrentLocationItem[]>;

  // Filter helpers
  hasActiveFilters: boolean;
  clearFilters: () => void;
  activeFilterDescription: string;
}

export function useReportsFilters({
  pageSize,
  currentPage,
}: UseReportsFiltersProps): UseReportsFiltersReturn {
  // 1. Filter state
  const [selectedLocationId, setSelectedLocationId] = useState<number | null>(null);
  const [selectedTimeRange, setSelectedTimeRange] = useState<TimeRangeFilter>('all');
  const [search, setSearch] = useState('');

  // 2. Fetch locations for dropdown
  const { locations, isLoading: isLoadingLocations } = useLocations();

  // 3. Fetch current locations. The server applies the search, the location
  // and the time range, so each page and the total describe the same rows.
  const debouncedSearch = useDebounce(search, 300);
  const {
    data: filteredData,
    totalCount,
    isLoading,
    error,
  } = useCurrentLocations({
    q: debouncedSearch || undefined,
    location_id: selectedLocationId ?? undefined,
    timeRange: selectedTimeRange,
    limit: pageSize,
    offset: (currentPage - 1) * pageSize,
  });

  // 4. Fetch every row that matches the active filters, for the export.
  // The bounds are calculated one time, so all pages of one export use the
  // same instant. The pages come in asset_external_key order: that order does
  // not change while they load, and last-seen order does when a scan arrives.
  // The rows then go back to the order of the screen, newest first.
  const fetchAllFiltered = useCallback(async () => {
    const { data: rows } = await fetchAllPages({
      q: debouncedSearch || undefined,
      location_id: selectedLocationId ?? undefined,
      ...timeRangeBounds(selectedTimeRange),
      sort: 'asset_external_key',
    });
    return rows.sort(
      (a, b) => new Date(b.asset_last_seen).getTime() - new Date(a.asset_last_seen).getTime()
    );
  }, [debouncedSearch, selectedLocationId, selectedTimeRange]);

  // 5. Helper: check if any filters are active
  const hasActiveFilters = useMemo(
    () => selectedLocationId !== null || selectedTimeRange !== 'all' || search !== '',
    [selectedLocationId, selectedTimeRange, search]
  );

  // 6. Helper: clear all filters
  const clearFilters = useCallback(() => {
    setSelectedLocationId(null);
    setSelectedTimeRange('all');
    setSearch('');
  }, []);

  // 7. Helper: generate description of active filters for empty state
  const activeFilterDescription = useMemo(() => {
    const parts: string[] = [];
    if (selectedLocationId) {
      const loc = locations.find((l) => l.id === selectedLocationId);
      if (loc) parts.push(`at "${loc.name}"`);
    }
    if (selectedTimeRange !== 'all') {
      const labels: Record<TimeRangeFilter, string> = {
        all: '',
        live: 'live',
        today: 'seen today',
        week: 'seen this week',
        stale: 'stale',
      };
      parts.push(labels[selectedTimeRange]);
    }
    if (search) parts.push(`matching "${search}"`);
    return parts.join(' and ');
  }, [selectedLocationId, selectedTimeRange, search, locations]);

  return {
    selectedLocationId,
    setSelectedLocationId,
    selectedTimeRange,
    setSelectedTimeRange,
    search,
    setSearch,
    locations,
    isLoadingLocations,
    filteredData,
    totalCount,
    isLoading,
    error,
    fetchAllFiltered,
    hasActiveFilters,
    clearFilters,
    activeFilterDescription,
  };
}
