/**
 * Tag Store - Manages RFID tag data and inventory state
 */
import { create } from 'zustand';
import { createJSONStorage, persist } from 'zustand/middleware';
import type { ReconciliationItem } from '@/utils/reconciliationUtils';
import { normalizeEpc, removeLeadingZeros, getMatchingKey, getRowKey } from '@/utils/reconciliationUtils';
import { useSettingsStore } from './settingsStore';
import { useAuthStore } from './authStore';
import { useOrgStore } from './orgStore';
import { combineScans } from './combineScans';
import { createStoreWithTracking } from './createStore';
import { lookupApi } from '@/lib/api/lookup';
import { ensureOrgContext } from '@/lib/auth/orgContext';
import { isSessionChange, orgIdOf } from '@/lib/auth/tokenOrg';
import { isThisTabOnly, tabStorage } from '@/lib/auth/sharedStorage';

// Module-level canary: track which org enrichment data belongs to
// Used to detect if central invalidation was bypassed (fail loudly)
let lastEnrichmentOrgId: number | null = null;

const SCAN_STORAGE_KEY = 'tag-storage';
let savedScan: string | null = null; // the scan in storage, as this tab last read or wrote it

// Tag classification type
export type TagType = 'asset' | 'location' | 'unknown';

// Define tag info type
export interface TagInfo {
  epc: string;
  displayEpc?: string;
  pc?: number;
  xpc?: number;
  rssi?: number;        // Now optional for unscanned recon items
  count: number;
  antenna?: number;     // Now optional for unscanned recon items
  timestamp?: number;   // Now optional for unscanned recon items
  reconciled?: boolean | null; // null = not on list, false = on list but not found, true = found

  // Time tracking fields
  firstSeenTime?: number;  // When tag was first seen
  lastSeenTime?: number;   // When tag was last seen
  readCount?: number;      // Total read count

  description?: string;
  // The user's own text from the reconciliation CSV. `description` shows it
  // ahead of the asset's description, and falls back to it when the org data
  // is cleared. `assetIdentifier` falls back to the CSV's asset ID the same way.
  reconciliationDescription?: string;
  reconciliationAssetIdentifier?: string;
  location?: string;

  // Memory-bank data, when "capture all tag data" was on for the scan that
  // produced this record (TRA-1251). Undefined means the bank was not read or
  // the tag refused the read; the reader does not distinguish the two.
  tid?: string;
  userData?: string;

  source: 'scan' | 'reconciliation' | 'rfid' | 'barcode';

  // Tag classification (TRA-312)
  type: TagType;

  // Asset fields (populated when type === 'asset')
  assetId?: number;
  assetName?: string;
  assetIdentifier?: string;

  // Location fields (populated when type === 'location')
  locationId?: number;
  locationName?: string;
}

// Tag Store interface
interface TagState {
  // Inventory state
  tags: TagInfo[];
  clearedAt: number;  // When the list was last cleared here, in ms
  selectedTag: TagInfo | null;
  displayFormat: 'hex' | 'decimal';

  // Sorting state
  sortColumn: string | null;
  sortDirection: 'asc' | 'desc';

  // Pagination state
  currentPage: number;
  pageSize: number;
  totalPages: number;

  // Locate data
  searchRunning: boolean;
  searchRSSI: number;
  searchTargetEPC: string;
  lastRSSIUpdateTime: number;

  // Internal lookup queue state (not persisted)
  _lookupQueue: Set<string>;
  _lookupTimer: ReturnType<typeof setTimeout> | null;
  _isLookupInProgress: boolean;

  // Actions
  setTags: (tags: TagInfo[]) => void;
  addTags: (tags: Partial<TagInfo>[]) => void;  // Add a batch of tags in one store write
  addTag: (tag: Partial<TagInfo>) => void;  // Add single tag
  clearTags: () => void;
  clearEnrichment: () => void;  // Drop org-resolved fields, keep the scan (TRA-1191)
  selectTag: (tag: TagInfo | null) => void;
  setDisplayFormat: (format: 'hex' | 'decimal') => void;
  mergeReconciliationTags: (items: ReconciliationItem[]) => void;
  setSortConfig: (column: string | null, direction: 'asc' | 'desc') => void;
  setSearchRSSI: (rssi: number) => void;  // Alias for updateSearchRSSI

  // Pagination actions
  setCurrentPage: (page: number) => void;
  setPageSize: (size: number) => void;
  goToNextPage: () => void;
  goToPreviousPage: () => void;
  goToFirstPage: () => void;
  goToLastPage: () => void;

  // Locate actions
  setSearchRunning: (running: boolean) => void;
  updateSearchRSSI: (rssi: number) => void;

  // Asset enrichment (async via API lookup)
  refreshAssetEnrichment: () => Promise<void>;

  // Internal lookup queue actions
  _queueManyForLookup: (epcs: string[]) => void;
  _flushLookupQueue: () => Promise<void>;
}

export const useTagStore = create<TagState>()(
  persist(
    createStoreWithTracking((set, get) => ({
  // Initial state
  tags: [],
  clearedAt: 0,
  selectedTag: null,
  displayFormat: 'decimal', // Default to decimal format

  // Sorting initial state - default to timestamp descending
  sortColumn: 'timestamp',
  sortDirection: 'desc',

  // Pagination initial state
  currentPage: 1,
  pageSize: 10, // Default page size
  totalPages: 1,

  // Locate initial state
  searchRunning: false,
  searchRSSI: -120, // Default to very low signal - UI interprets ≤ -120 as "not found"
  searchTargetEPC: '',
  lastRSSIUpdateTime: 0,

  // Internal lookup queue state (not persisted)
  _lookupQueue: new Set<string>(),
  _lookupTimer: null,
  _isLookupInProgress: false,
  
  
  // Actions
  setTags: (tags) => {
    const { pageSize, currentPage } = get();
    
    // Limit maximum tags to prevent memory issues in long-running sessions
    const MAX_TAGS = 10000; // Reasonable limit for UI performance
    if (tags.length > MAX_TAGS) {
      console.warn(`Tag limit exceeded: ${tags.length} tags. Keeping most recent ${MAX_TAGS} tags.`);
      // Keep the most recent tags (they're at the end of the array)
      tags = tags.slice(-MAX_TAGS);
    }
    
    
    const totalPages = Math.max(1, Math.ceil(tags.length / pageSize));
    // If current page is beyond new total pages, reset to last valid page
    const validCurrentPage = currentPage > totalPages ? totalPages : currentPage;
    set({ 
      tags, 
      totalPages,
      currentPage: validCurrentPage
    });
  },
  clearTags: () => set((state) => ({
    tags: [],
    // Not when following another tab, which may have scanned more since it cleared.
    clearedAt: isThisTabOnly() ? state.clearedAt : Date.now(),
    totalPages: 1,
    currentPage: 1,
  })),

  /**
   * Drop everything the current org resolved these tags to, and keep the scan.
   *
   * An EPC the reader physically observed belongs to no org — it is a fact about
   * what was in front of the antenna. The asset or location it maps to is
   * org-scoped, and must not survive a change of org context. Those are two
   * different lifetimes, and `clearTags` collapsed them into one (TRA-1191).
   *
   * Tags land back on `unknown`, which is what `refreshAssetEnrichment` selects
   * on, so the next lookup picks them up on its own.
   */
  clearEnrichment: () => {
    set((state) => ({
      tags: state.tags.map(tag => ({
        ...tag,
        type: 'unknown' as const,
        assetId: undefined,
        assetName: undefined,
        assetIdentifier: tag.reconciliationAssetIdentifier,
        locationId: undefined,
        locationName: undefined,
        description: tag.reconciliationDescription,
      })),
    }));
  },

  selectTag: (tag) => set({ selectedTag: tag }),
  setDisplayFormat: (format) => set({ displayFormat: format }),
  setSortConfig: (column, direction) => set({ sortColumn: column, sortDirection: direction }),
  
  // Pagination actions
  setCurrentPage: (page) => {
    const { totalPages } = get();
    const validPage = Math.max(1, Math.min(page, totalPages));
    set({ currentPage: validPage });
  },
  setPageSize: (size) => {
    const { tags, currentPage } = get();
    const newTotalPages = Math.max(1, Math.ceil(tags.length / size));
    const validCurrentPage = currentPage > newTotalPages ? newTotalPages : currentPage;
    set({ 
      pageSize: size, 
      totalPages: newTotalPages,
      currentPage: validCurrentPage
    });
  },
  goToNextPage: () => {
    const { currentPage, totalPages } = get();
    if (currentPage < totalPages) {
      set({ currentPage: currentPage + 1 });
    }
  },
  goToPreviousPage: () => {
    const { currentPage } = get();
    if (currentPage > 1) {
      set({ currentPage: currentPage - 1 });
    }
  },
  goToFirstPage: () => set({ currentPage: 1 }),
  goToLastPage: () => {
    const { totalPages } = get();
    set({ currentPage: totalPages });
  },
  
  mergeReconciliationTags: (items) => set((state) => {
    const tagMap = new Map<string, TagInfo>();
    
    const { showLeadingZeros } = useSettingsStore.getState();

    // Two barcodes can be separate rows and still both be on the file, because
    // the file's values are normalized.
    const tagsByFileKey = new Map<string, TagInfo[]>();
    state.tags.forEach(tag => {
      tagMap.set(getRowKey(tag, showLeadingZeros), tag);
    });
    tagMap.forEach(tag => {
      const key = getMatchingKey(tag.epc, showLeadingZeros);
      tagsByFileKey.set(key, [...(tagsByFileKey.get(key) ?? []), tag]);
    });

    // Merge reconciliation items
    items.forEach(item => {
      const normalizedEpc = normalizeEpc(item.epc);
      const matchingKey = getMatchingKey(normalizedEpc, showLeadingZeros);
      const onList = tagsByFileKey.get(matchingKey);

      if (onList) {
        for (const existing of onList) {
          // Update existing tag with reconciliation data
          existing.reconciled = existing.source !== 'reconciliation';
          existing.assetIdentifier = item.assetIdentifier;
          existing.reconciliationAssetIdentifier = item.assetIdentifier;
          existing.description = item.description;
          existing.reconciliationDescription = item.description;
          existing.location = item.location;
          // Copy RSSI from reconciliation data if not already set
          if (item.rssi !== undefined && existing.rssi === undefined) {
            existing.rssi = item.rssi;
          }
          // Update displayEpc based on current setting
          if (existing.source !== 'barcode') {
            existing.displayEpc = showLeadingZeros ? normalizedEpc : removeLeadingZeros(normalizedEpc);
          }
        }
      } else {
        // Add new reconciliation item
        const fileRow: TagInfo = {
          epc: normalizedEpc,
          displayEpc: showLeadingZeros ? normalizedEpc : removeLeadingZeros(normalizedEpc),
          count: 0,
          reconciled: false,
          source: 'reconciliation' as const,
          type: 'unknown',
          assetIdentifier: item.assetIdentifier,
          reconciliationAssetIdentifier: item.assetIdentifier,
          description: item.description,
          reconciliationDescription: item.description,
          location: item.location,
          rssi: item.rssi,
        };
        tagMap.set(matchingKey, fileRow);
        tagsByFileKey.set(matchingKey, [fileRow]);
      }
    });
    
    const newTags = Array.from(tagMap.values());
    const totalPages = Math.max(1, Math.ceil(newTags.length / state.pageSize));
    const validCurrentPage = state.currentPage > totalPages ? totalPages : state.currentPage;
    
    return { 
      tags: newTags,
      totalPages,
      currentPage: validCurrentPage
    };
  }),
  
  // TRA-1150: one store write per packet, not per read.
  //
  // Web Bluetooth is main-thread-only, so cs108-ble-transport registers its
  // characteristicvaluechanged listener on the main thread and relays every
  // inbound byte to the worker over a MessagePort. Command ACKs therefore share
  // a thread with React. The previous per-read implementation did an O(n) key
  // scan, an O(n) array copy and a zustand notify for EVERY tag read — O(reads x
  // unique) per burst. On a dense field that kept the main thread busy for the
  // whole scan, so the queued notification carrying the stop-scan ACK was not
  // dispatched before the worker's command timeout fired and wedged the reader.
  //
  // The matching-key index is built once per batch rather than rescanned per
  // read. It is deliberately not cached across batches: getMatchingKey depends
  // on the showLeadingZeros setting, and a stale index would silently mismatch
  // tags. Per-batch is O(n) once and needs no invalidation.
  addTags: (incoming) => {
    if (incoming.length === 0) return;

    const { showLeadingZeros } = useSettingsStore.getState();
    const newEpcs: string[] = [];

    set((state) => {
      const now = Date.now();
      const newTags = [...state.tags];

      const indexByKey = new Map<string, number>();
      for (let i = 0; i < newTags.length; i++) {
        indexByKey.set(getRowKey(newTags[i], showLeadingZeros), i);
      }

      for (const tag of incoming) {
        const epc = tag.epc || '';
        const isBarcode = tag.source === 'barcode';
        const displayEpc = isBarcode ? epc : removeLeadingZeros(epc);

        // Use canonical matching key so scanned tags (full EPC) match
        // reconciliation stubs (short EPC from CSV)
        const matchKey = getRowKey({ epc, source: tag.source ?? 'rfid' }, showLeadingZeros);
        let existingIndex = indexByKey.get(matchKey);
        if (existingIndex === undefined && isBarcode) {
          // A file row has only the normalized value, so look for it by that.
          const fileKey = getMatchingKey(epc, showLeadingZeros);
          const fileIndex = indexByKey.get(fileKey);
          if (fileIndex !== undefined && newTags[fileIndex].source === 'reconciliation') {
            existingIndex = fileIndex;
            indexByKey.delete(fileKey);
            indexByKey.set(matchKey, fileIndex);
          }
        }

        if (existingIndex !== undefined) {
          const existing = newTags[existingIndex];
          // If this is a reconciliation stub being scanned for the first time,
          // promote it: update source, mark as found, keep reconciliation metadata
          const isReconStub = existing.source === 'reconciliation';
          newTags[existingIndex] = {
            ...existing,
            ...tag,
            // Keep reconciliation metadata from the stub
            assetIdentifier: existing.assetIdentifier ?? tag.assetIdentifier,
            description: existing.description ?? tag.description,
            location: existing.location ?? tag.location,
            // Bank data is sticky, and deliberately not left to the spread
            // above. Every mapped record carries tid and userData as keys —
            // undefined when the read was refused — so a spread would let one
            // refused re-read erase a value an earlier round had successfully
            // obtained, with nothing to show that it happened. A bank read
            // that succeeded once is the result we want (TRA-1251).
            tid: tag.tid ?? existing.tid,
            userData: tag.userData ?? existing.userData,
            // Promote stub to scanned tag
            epc: isReconStub ? epc : existing.epc,
            displayEpc,
            source: isReconStub ? (tag.source ?? 'rfid' as const) : existing.source,
            reconciled: existing.reconciled != null ? true : existing.reconciled,
            // A CSV-only row has never been read; its first read is now.
            firstSeenTime: existing.firstSeenTime ?? (isReconStub ? now : undefined),
            lastSeenTime: now,
            readCount: (existing.readCount || 0) + 1,
            count: (existing.count || 0) + 1,
            timestamp: now
          };
        } else {
          // Create new tag - classification done asynchronously via lookup API
          const newTag: TagInfo = {
            epc,
            displayEpc,
            count: 1,
            source: 'rfid',
            type: 'unknown',
            firstSeenTime: now,
            lastSeenTime: now,
            readCount: 1,
            timestamp: now,
            ...tag,
          };
          newTags.push(newTag);
          // Register immediately so a repeat of this EPC later in the SAME batch
          // merges into it instead of appending a duplicate row.
          indexByKey.set(matchKey, newTags.length - 1);
          if (epc) newEpcs.push(epc);
        }
      }

      const totalPages = Math.max(1, Math.ceil(newTags.length / state.pageSize));
      const validCurrentPage = state.currentPage > totalPages ? totalPages : state.currentPage;

      return {
        tags: newTags,
        totalPages,
        currentPage: validCurrentPage
      };
    });

    // Queue all new tags for batch lookup to classify as asset or location.
    // One timer reset for the whole batch, not one per new tag.
    if (newEpcs.length > 0) {
      get()._queueManyForLookup(newEpcs);
    }
  },

  addTag: (tag) => {
    get().addTags([tag]);
  },

  // Locate actions
  setSearchRunning: (running) => set((state) => {
    // When starting a search, clear all tags to ensure clean state
    if (running && !state.searchRunning) {
      // Clear tags when transitioning from not-searching to searching
      useTagStore.getState().clearTags();
    }

    return {
      searchRunning: running,
      // Reset search RSSI when stopping search
      searchRSSI: running ? state.searchRSSI : -120
    };
  }),
  updateSearchRSSI: (rssi) => set({ 
    searchRSSI: rssi,
    lastRSSIUpdateTime: Date.now()
  }),
  setSearchRSSI: (rssi) => set({
    searchRSSI: rssi,
    lastRSSIUpdateTime: Date.now()
  }),

  // Re-enrich all tags with current asset/location data via API lookup
  refreshAssetEnrichment: async () => {
    const state = get();
    // Get all EPCs that haven't been classified yet (no assetId AND no locationId)
    const unenriched = state.tags
      .filter(t => t.assetId === undefined && t.locationId === undefined)
      .map(t => t.epc)
      .filter(Boolean);

    console.log('[TagStore] refreshAssetEnrichment', {
      total: state.tags.length,
      unenriched: unenriched.length,
    });

    if (unenriched.length === 0) return;

    // Add to queue and flush immediately
    unenriched.forEach(epc => get()._lookupQueue.add(epc));
    await get()._flushLookupQueue();
  },

  // Queue several EPCs with a single debounce timer reset (TRA-1150).
  // The per-EPC form below resets the timer and calls set() once per new tag,
  // which put another store notification on the hot scan path.
  _queueManyForLookup: (epcs: string[]) => {
    const state = get();
    epcs.forEach(epc => state._lookupQueue.add(epc));

    // Clear existing timer and set new one (debounce at 500ms)
    if (state._lookupTimer) {
      clearTimeout(state._lookupTimer);
    }

    const timer = setTimeout(() => {
      get()._flushLookupQueue();
    }, 500);

    set({ _lookupTimer: timer });
  },

  // Flush the lookup queue and call the batch API
  _flushLookupQueue: async () => {
    // Skip API call for anonymous users - keep queue intact for later
    const isAuthenticated = useAuthStore.getState().isAuthenticated;
    if (!isAuthenticated) {
      console.log('[TagStore] _flushLookupQueue: skipped, anonymous', {
        queued: get()._lookupQueue.size,
      });
      return;
    }

    const state = get();

    // Don't run if already in progress or queue is empty
    if (state._isLookupInProgress || state._lookupQueue.size === 0) {
      console.log('[TagStore] _flushLookupQueue: skipped', {
        inProgress: state._isLookupInProgress,
        queued: state._lookupQueue.size,
      });
      return;
    }

    // Take snapshot of queue and clear it
    const epcs = Array.from(state._lookupQueue);
    set({
      _lookupQueue: new Set<string>(),
      _isLookupInProgress: true,
      _lookupTimer: null,
    });

    let requeuedAfterError = false;
    let sentToken: string | null | undefined;

    try {
      await ensureOrgContext();
      sentToken = useAuthStore.getState().token;
      const response = await lookupApi.byTags({ type: 'rfid', values: epcs });
      const results = response.data.data;

      // Get current org ID to track which org this enrichment belongs to
      const currentOrgId = useOrgStore.getState().currentOrg?.id ?? null;

      // Canary: detect if central invalidation was bypassed
      if (lastEnrichmentOrgId !== null && lastEnrichmentOrgId !== currentOrgId) {
        console.warn('[tagStore] Stale enrichment detected - central invalidation may have been bypassed');
      }

      // Update tags with asset OR location info from lookup results (TRA-312/TRA-313)
      set((state) => ({
        tags: state.tags.map(tag => {
          const result = results[tag.epc];
          if (result?.asset) {
            return {
              ...tag,
              type: 'asset' as TagType,
              assetId: result.asset.id,
              assetName: result.asset.name,
              assetIdentifier: result.asset.external_key,
              description: tag.reconciliationDescription || result.asset.description || undefined,
            };
          } else if (result?.location) {
            return {
              ...tag,
              type: 'location' as TagType,
              locationId: result.location.id,
              locationName: result.location.name,
            };
          }
          return tag;
        }),
      }));

      // Track which org this enrichment belongs to (for canary detection)
      const hasResults = Object.values(results).some((r: any) => r?.asset || r?.location);
      if (hasResults) {
        lastEnrichmentOrgId = currentOrgId;
      }
    } catch (error) {
      // A lookup that fails after the tokens changed (a logout and login, or a
      // refresh) is asked again at once, or the new session's lookup, queued
      // meanwhile, waits for the next scan.
      const tokenChanged = sentToken !== undefined && useAuthStore.getState().token !== sentToken;
      if (isSessionChange(error) || tokenChanged) {
        // Ask again under the new session, for what is still on the list.
        const listed = new Set(get().tags.map(tag => tag.epc));
        epcs.filter(epc => listed.has(epc)).forEach(epc => get()._lookupQueue.add(epc));
        return; // `finally` sends the queue
      }
      console.error('[TagStore] _flushLookupQueue: API error', error);
      // On error, re-queue the EPCs for retry on next batch — the next scan,
      // the next login, or the next explicit refreshAssetEnrichment().
      epcs.forEach(epc => get()._lookupQueue.add(epc));
      requeuedAfterError = true;
    } finally {
      set({ _isLookupInProgress: false });

      // Check if items were added to queue while we were processing.
      // This handles the race condition where multiple callers try to flush.
      //
      // TRA-1093: deliberately NOT rescheduled when the queue is only non-empty
      // because *we* just put the failed batch back. Pairing the error re-queue
      // with this immediate re-flush is a closed loop: the batch fails, gets
      // re-queued, is immediately retried, fails again. Measured at ~930
      // iterations/second with no backoff and no cap, running for as long as the
      // API stays unhealthy — a self-inflicted request storm in production, and
      // in the unit suite a chain that outlives its test file and starves later
      // files' event loops (that was the CI flake this ticket was filed for).
      if (!requeuedAfterError && get()._lookupQueue.size > 0) {
        // Schedule another flush (use setTimeout to avoid stack overflow)
        setTimeout(() => get()._flushLookupQueue(), 0);
      }
    }
  },

  }), 'TagStore'),
  {
    name: SCAN_STORAGE_KEY,
    storage: createJSONStorage(() => tabStorage((value) => (savedScan = value))),
    merge: (saved, current) => {
      const state = { ...current, clearedAt: 0, ...(saved as Partial<TagState> | undefined) };
      state.tags = combineScans(current, state, useSettingsStore.getState().showLeadingZeros);
      state.clearedAt = Math.max(state.clearedAt, current.clearedAt);
      const totalPages = Math.max(1, Math.ceil(state.tags.length / state.pageSize));
      return { ...state, totalPages, currentPage: Math.min(state.currentPage, totalPages) };
    },
    partialize: (state: TagState) => ({
      tags: state.tags,
      clearedAt: state.clearedAt,
      currentPage: state.currentPage,
      sortColumn: state.sortColumn,
      sortDirection: state.sortDirection
    })
  }
  )
);

// Re-enrich tags when user logs in (for tags scanned while anonymous)
useAuthStore.subscribe((state, prevState) => {
  // Another tab switched user or org. Drop the list before the page remounts: its first
  // change, such as going to page 1, would save the old org's tags over the new scan.
  const hadOrg = prevState.isAuthenticated && !!prevState.token && !!orgIdOf(prevState.token);
  if (state.takeovers !== prevState.takeovers && state.token && hadOrg) useTagStore.getState().clearTags();

  if (state.isAuthenticated !== prevState.isAuthenticated) {
    // Add the scan another tab saved since, or this tab's copy would replace it.
    // `persist` is missing when the browser blocks storage.
    const savedElsewhere = !!useTagStore.persist && localStorage.getItem(SCAN_STORAGE_KEY) !== savedScan;
    if (savedElsewhere) void useTagStore.persist.rehydrate();

    // On a login only for another tab's scan, so that all of it is looked up here
    // too: a page reload also counts as a login, and must keep what it has. Shares
    // the store action with the org-scoped invalidation rather than repeating the
    // field list. Two hand-rolled copies of "strip the org-scoped fields" is how one
    // of them silently stops matching TagInfo (TRA-1191).
    if (savedElsewhere || !state.isAuthenticated) useTagStore.getState().clearEnrichment();
  }

  // Only react to login (false -> true transition)
  if (state.isAuthenticated && !prevState.isAuthenticated) {
    // User just logged in - re-enrich any unenriched tags from localStorage
    // Note: _lookupQueue is not persisted, so we must use refreshAssetEnrichment
    // which finds tags without assetId/locationId and queues them for lookup
    const tagState = useTagStore.getState();
    console.log('[TagStore] Auth subscription: login detected', {
      tagCount: tagState.tags.length,
      unenriched: tagState.tags.filter(t => t.assetId === undefined && t.locationId === undefined).length,
    });
    tagState.refreshAssetEnrichment();
  }

  // The access token dropped (a logout, or initialize() starting to resume a stored
  // session) also ends what this tab may show. A page load starts signed out, so an
  // expired token never makes the change above, and a device an earlier build left
  // with no access token never drops one: the names stored with the scan would stay.
  const tokenDropped = !!prevState.token && !state.token;
  const resuming = state.isResumingSession && !prevState.isResumingSession;
  if (tokenDropped || resuming) useTagStore.getState().clearEnrichment();
});

// Note: Org-scoped cache invalidation (including tag clearing) is now handled
// centrally by invalidateAllOrgScopedData() in @/lib/cache/orgScopedCache.ts
// The subscription that was here has been removed to avoid scattered invalidation.