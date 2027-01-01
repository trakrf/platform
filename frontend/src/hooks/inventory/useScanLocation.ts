import { useState, useCallback, useMemo, useRef, useEffect } from 'react';
import type { TagInfo } from '@/stores/tagStore';
import type { Location } from '@/types/locations';
import { latestBarcodeLocation } from '@/utils/barcodeLocation';

/**
 * The Scan page's location: picked by hand, read from a location barcode, or
 * detected from location tags (strongest signal wins), and the one a save
 * writes to.
 */
export function useScanLocation(tags: TagInfo[], locations: Location[]) {
  // Manual location selection state. A location barcode scan (TRA-1031)
  // also lands here — it behaves like a manual pick but displays as a scan,
  // so track where the current pick came from.
  const [manualLocationId, setManualLocationId] = useState<number | null>(null);
  const [manualLocationSource, setManualLocationSource] = useState<'user' | 'barcode'>('user');

  const onLocationChange = useCallback((locationId: number | null) => {
    setManualLocationId(locationId);
    setManualLocationSource('user');
  }, []);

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

  // How the shown location was found: auto-detected locations always come from a tag.
  const detectionMethod = useMemo(() => {
    if (manualLocationId) {
      return manualLocationSource === 'barcode' ? ('barcode' as const) : ('manual' as const);
    }
    return detectedLocation ? ('tag' as const) : null;
  }, [manualLocationId, manualLocationSource, detectedLocation]);

  // Clear resets the location selection too: the manual/barcode pick and
  // its scan gate, so a re-scan of the same location barcode re-applies.
  const resetLocation = useCallback(() => {
    setManualLocationId(null);
    setManualLocationSource('user');
    lastBarcodeLocationSeenRef.current = 0;
  }, []);

  return { detectedLocation, detectionMethod, manualLocationId, resolvedLocation, onLocationChange, resetLocation };
}
