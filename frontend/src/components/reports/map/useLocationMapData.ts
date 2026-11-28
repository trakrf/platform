/**
 * Data for the location map tab (TRA-1402): the org's maps, the selected
 * map and its image, and each asset's live record from the map's stream
 * (TRA-1430). While paused (editing pins) the stream is closed; reopening it
 * starts from a fresh snapshot.
 */

import { useCallback, useEffect, useState } from 'react';
import { locationMapsApi, openLocationMapStream } from '@/lib/api/locationMaps';
import { API_BASE_URL } from '@/lib/api/client';
import { useAuthStore } from '@/stores/authStore';
import type { LocationMap, LocationMapSummary } from '@/types/locationMaps';
import { applyFrame, dropIfNotHeard, type LiveRecords } from './mapPresence';

/** How long a not-heard asset takes to fade off the map. */
export const FADE_MS = 1000;

export function useLocationMapData(selectedId: number | null, paused: boolean) {
  const [maps, setMaps] = useState<LocationMapSummary[]>([]);
  const [mapsLoaded, setMapsLoaded] = useState(false);
  const [map, setMap] = useState<LocationMap | null>(null);
  const [imageUrl, setImageUrl] = useState<string | null>(null);
  /** null until the stream's first snapshot. */
  const [records, setRecords] = useState<LiveRecords | null>(null);
  const [streamError, setStreamError] = useState(false);

  const reloadMaps = useCallback(async () => {
    try {
      const { data } = await locationMapsApi.list();
      setMaps(data.data);
    } catch {
      setMaps([]);
    } finally {
      setMapsLoaded(true);
    }
  }, []);

  useEffect(() => {
    void reloadMaps();
  }, [reloadMaps]);

  // Selected map metadata.
  const reloadMap = useCallback(async () => {
    if (selectedId == null) {
      setMap(null);
      return;
    }
    try {
      const { data } = await locationMapsApi.get(selectedId);
      setMap(data.data);
    } catch {
      setMap(null);
    }
  }, [selectedId]);

  useEffect(() => {
    void reloadMap();
  }, [reloadMap]);

  // Image: refetch only when the image itself changes (sha256).
  const mapId = map?.location_id ?? null;
  const sha = map?.sha256 ?? null;
  useEffect(() => {
    if (mapId == null || !sha) {
      setImageUrl(null);
      return;
    }
    let url: string | null = null;
    let cancelled = false;
    (async () => {
      try {
        const { data } = await locationMapsApi.getImageBlob(mapId);
        if (cancelled) return;
        url = URL.createObjectURL(data);
        setImageUrl(url);
      } catch {
        if (!cancelled) setImageUrl(null);
      }
    })();
    return () => {
      cancelled = true;
      if (url) URL.revokeObjectURL(url);
    };
  }, [mapId, sha]);

  // Live records over the map's stream. A not-heard asset fades for FADE_MS,
  // then goes; when it aged out is the presence layer's call, not the map's.
  useEffect(() => {
    setRecords(null);
    if (mapId == null || paused) return;
    const timers = new Set<ReturnType<typeof setTimeout>>();
    const handle = openLocationMapStream({
      baseURL: API_BASE_URL,
      locationId: mapId,
      getToken: () => useAuthStore.getState().token,
      onUnauthorized: async () => {
        try {
          return await useAuthStore.getState().refresh();
        } catch {
          return false;
        }
      },
      onOpen: () => setStreamError(false),
      onError: () => setStreamError(true),
      onFrames: (frames) => {
        setRecords((prev) => frames.reduce(applyFrame, prev ?? new Map()));
        for (const f of frames) {
          if (f.type !== 'record' || f.record.kind !== 'not_heard') continue;
          const id = f.record.asset_id;
          const t = setTimeout(() => {
            timers.delete(t);
            setRecords((prev) => (prev ? dropIfNotHeard(prev, id) : prev));
          }, FADE_MS);
          timers.add(t);
        }
      },
    });
    return () => {
      handle.close();
      timers.forEach(clearTimeout);
    };
  }, [mapId, paused, map?.pins]);

  return { maps, mapsLoaded, reloadMaps, map, setMap, reloadMap, imageUrl, records, streamError };
}
