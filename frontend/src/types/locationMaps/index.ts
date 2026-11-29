/**
 * Location maps (TRA-1402): a floor plan or site image on a parent location,
 * its descendant locations pinned on it, and who is in each pinned zone now.
 * Mirrors backend/internal/models/locationmap and the map stream's records
 * (backend/internal/handlers/locationmaps/stream.go).
 */

/** A location's position on a map, as a percentage (0–100) of the image. */
export interface MapPin {
  location_id: number;
  x_pct: number;
  y_pct: number;
}

export interface LocationMap {
  location_id: number;
  location_name: string;
  content_type: string;
  byte_size: number;
  sha256: string;
  updated_at: string;
  pins: MapPin[];
}

export interface LocationMapSummary {
  location_id: number;
  location_name: string;
  pin_count: number;
  updated_at: string;
}

/**
 * One asset's live position from the presence layer (ADR 0028), plus the
 * asset fields the map shows. `not_heard`: aged out of every location, with
 * location_id the last live room. `stored`: not heard since a server restart,
 * so the stored room, confidence 0. alternate_location_id is set only while
 * the room is uncertain; the producer owns that threshold.
 */
export interface LiveRecord {
  kind: 'position' | 'not_heard';
  asset_id: number;
  observed_at: string;
  source: 'rssi_arbiter' | 'fixed_reader' | 'stored' | 'aoa';
  location_id: number;
  confidence: number;
  alternate_location_id?: number;
  stored_location_id: number | null;
  last_heard_at?: string;
  name: string;
  external_key: string;
  is_person: boolean;
}

/** A person or asset inside the map's subtree. location_id is where it
 *  actually is, which may be below the pin it is drawn at. */
export interface MapOccupant {
  asset_id: number;
  name: string;
  external_key: string;
  is_person: boolean;
  location_id: number;
  location_name: string;
  /** When it was last seen; null while it is heard live. */
  last_seen: string | null;
  /** Not heard any more: shown fading, then removed. */
  fading: boolean;
}

export interface MapZoneOccupancy {
  location_id: number;
  name: string;
  x_pct: number;
  y_pct: number;
  /** Someone here may be in a neighbouring room instead. */
  uncertain: boolean;
  occupants: MapOccupant[];
}

/** The map's live picture, rolled up from records on the client. */
export interface MapPresence {
  zones: MapZoneOccupancy[];
  /** In the map's subtree but under no pin. */
  unplaced: MapOccupant[];
}
