/**
 * Pure helpers for the location map (TRA-1402). No React, unit-tested.
 */

import type { LiveRecord, MapOccupant, MapPin, MapPresence, MapZoneOccupancy } from '@/types/locationMaps';
import type { Location } from '@/types/locations';
import type { MapStreamFrame } from '@/lib/api/locationMaps';

/** The map's live records, one per asset. */
export type LiveRecords = Map<number, LiveRecord>;

/** Apply a stream frame: a snapshot replaces everything, a record upserts. */
export function applyFrame(prev: LiveRecords, f: MapStreamFrame): LiveRecords {
  if (f.type === 'snapshot') return new Map(f.records.map((r) => [r.asset_id, r]));
  return new Map(prev).set(f.record.asset_id, f.record);
}

/** End of a not-heard asset's fade: remove it, unless it was heard again. */
export function dropIfNotHeard(prev: LiveRecords, assetId: number): LiveRecords {
  if (prev.get(assetId)?.kind !== 'not_heard') return prev;
  const next = new Map(prev);
  next.delete(assetId);
  return next;
}

/**
 * Where a location is drawn: itself when pinned, else its nearest pinned
 * ancestor below the map location. zone is null for a location in the
 * subtree under no pin; inSubtree is false outside the map's subtree.
 */
function rollUp(
  mapLocationId: number,
  byId: Map<number, Location>,
  pinned: Set<number>,
  locationId: number,
): { zone: number | null; inSubtree: boolean } {
  let cur = locationId;
  // The cap guards against a parent cycle the location writes forbid.
  for (let steps = 0; steps <= byId.size; steps++) {
    if (cur === mapLocationId) return { zone: null, inSubtree: true };
    if (pinned.has(cur)) return { zone: cur, inSubtree: true };
    const parent = byId.get(cur)?.parent_id;
    if (parent == null) break;
    cur = parent;
  }
  return { zone: null, inSubtree: false };
}

/**
 * Roll live records up to the map's pinned zones: each asset at its
 * location's pin or the nearest pinned ancestor's, the rest of the subtree in
 * unplaced. A zone is uncertain when someone there, or someone whose
 * alternate room it is, has an alternate room. seenWithinSeconds (0 = no
 * limit) applies to stored-room fallbacks only: a live record is heard now.
 */
export function buildPresence(
  mapLocationId: number,
  pins: MapPin[],
  locations: Location[],
  records: LiveRecords,
  seenWithinSeconds: number,
  now: number = Date.now(),
): MapPresence {
  const byId = new Map(locations.map((l) => [l.id, l]));
  const pinned = new Set(pins.map((p) => p.location_id));
  const zones: MapZoneOccupancy[] = pins.map((p) => ({
    ...p,
    name: byId.get(p.location_id)?.name ?? '',
    uncertain: false,
    occupants: [],
  }));
  const zoneById = new Map(zones.map((z) => [z.location_id, z]));
  const unplaced: MapOccupant[] = [];

  for (const r of records.values()) {
    const stored = r.source === 'stored';
    if (stored && seenWithinSeconds > 0 && now - Date.parse(r.observed_at) > seenWithinSeconds * 1000) continue;
    const at = rollUp(mapLocationId, byId, pinned, r.location_id);
    if (!at.inSubtree) continue;
    const occ: MapOccupant = {
      asset_id: r.asset_id,
      name: r.name,
      external_key: r.external_key,
      is_person: r.is_person,
      location_id: r.location_id,
      location_name: byId.get(r.location_id)?.name ?? '',
      last_seen: r.kind === 'not_heard' ? (r.last_heard_at ?? r.observed_at) : stored ? r.observed_at : null,
      fading: r.kind === 'not_heard',
    };
    const zone = at.zone == null ? undefined : zoneById.get(at.zone);
    if (!zone) {
      unplaced.push(occ);
      continue;
    }
    zone.occupants.push(occ);
    if (r.alternate_location_id != null) {
      zone.uncertain = true;
      const alt = rollUp(mapLocationId, byId, pinned, r.alternate_location_id).zone;
      if (alt != null) zoneById.get(alt)!.uncertain = true;
    }
  }
  return { zones, unplaced };
}

export type OccupantKind = 'all' | 'people' | 'assets';

export interface PresenceFilter {
  kind: OccupantKind;
  /** Case-insensitive substring on name or external key. Empty = no filter. */
  q: string;
}

function matches(o: MapOccupant, f: PresenceFilter, q: string): boolean {
  if (f.kind === 'people' && !o.is_person) return false;
  if (f.kind === 'assets' && o.is_person) return false;
  if (!q) return true;
  return o.name.toLowerCase().includes(q) || o.external_key.toLowerCase().includes(q);
}

/** Filter occupants everywhere on the map. Zones stay, even when emptied, so
 *  the pins don't jump around as the filter changes. */
export function filterPresence(p: MapPresence, f: PresenceFilter): MapPresence {
  const q = f.q.trim().toLowerCase();
  if (f.kind === 'all' && !q) return p;
  return {
    ...p,
    zones: p.zones.map((z) => ({ ...z, occupants: z.occupants.filter((o) => matches(o, f, q)) })),
    unplaced: p.unplaced.filter((o) => matches(o, f, q)),
  };
}

interface RectLike {
  left: number;
  top: number;
  width: number;
  height: number;
}

const clampPct = (v: number) => Math.min(100, Math.max(0, Math.round(v * 100) / 100));

/** Convert a click on the rendered image to a stored pin position. */
export function pinPercentFromClick(
  rect: RectLike,
  clientX: number,
  clientY: number,
): { x_pct: number; y_pct: number } {
  return {
    x_pct: clampPct(((clientX - rect.left) / rect.width) * 100),
    y_pct: clampPct(((clientY - rect.top) / rect.height) * 100),
  };
}

/** Every location below rootId, in list order. */
export function descendantsOf(rootId: number, all: Location[]): Location[] {
  const children = new Map<number, Location[]>();
  for (const l of all) {
    if (l.parent_id == null) continue;
    const list = children.get(l.parent_id) ?? [];
    list.push(l);
    children.set(l.parent_id, list);
  }
  const out = new Set<number>();
  const stack = [rootId];
  while (stack.length) {
    const id = stack.pop()!;
    for (const c of children.get(id) ?? []) {
      if (!out.has(c.id) && c.id !== rootId) {
        out.add(c.id);
        stack.push(c.id);
      }
    }
  }
  return all.filter((l) => out.has(l.id));
}

/** "just now", "3 min ago", "2 h ago", "4 d ago". */
export function relativeTime(iso: string, now: number = Date.now()): string {
  const secs = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (secs < 60) return 'just now';
  const mins = Math.floor(secs / 60);
  if (mins < 60) return `${mins} min ago`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours} h ago`;
  return `${Math.floor(hours / 24)} d ago`;
}
