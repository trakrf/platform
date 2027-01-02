/**
 * Scan Device Management Types
 *
 * Core TypeScript types for scan device (reader) + scan point management.
 * Matches the internal, session-authenticated backend endpoints under
 * /api/v1/scan-devices and /api/v1/scan-points.
 */

export type ScanDeviceType = 'csl_cs463' | 'gl_s10' | 'esp32_ble_generic' | 'csl_cs108';

export type ScanTransport = 'mqtt' | 'web_ble';

/**
 * Core ScanDevice entity — matches the backend scan_devices JSON shape.
 */
export interface ScanDevice {
  id: number;
  org_id: number;
  name: string;
  type: ScanDeviceType;
  transport: ScanTransport;
  publish_topic?: string | null;
  serial_number?: string | null;
  model?: string | null;
  description: string;
  metadata?: Record<string, unknown>;
  valid_from: string;
  valid_to?: string | null;
  is_active: boolean;
  created_at: string;
  updated_at?: string | null;
  deleted_at?: string | null;
}

export interface CreateScanDeviceRequest {
  name: string;
  type: ScanDeviceType;
  transport?: ScanTransport;
  publish_topic?: string | null;
  serial_number?: string | null;
  model?: string | null;
  description?: string | null;
  metadata?: Record<string, unknown>;
  is_active?: boolean;
}

export interface UpdateScanDeviceRequest {
  name?: string;
  type?: ScanDeviceType;
  transport?: ScanTransport;
  publish_topic?: string | null;
  serial_number?: string | null;
  model?: string | null;
  description?: string | null;
  metadata?: Record<string, unknown>;
  is_active?: boolean;
}

/**
 * Core ScanPoint entity — a logical scan point belonging to a scan device.
 */
export interface ScanPoint {
  id: number;
  org_id: number;
  scan_device_id: number;
  location_id?: number | null;
  name: string;
  antenna_port?: number | null;
  description: string;
  metadata?: Record<string, unknown>;
  valid_from: string;
  valid_to?: string | null;
  is_active: boolean;
  created_at: string;
  updated_at?: string | null;
  deleted_at?: string | null;
}

export interface CreateScanPointRequest {
  name: string;
  location_id?: number | null;
  antenna_port?: number | null;
  description?: string | null;
  metadata?: Record<string, unknown>;
  is_active?: boolean;
}

export interface UpdateScanPointRequest {
  name?: string;
  location_id?: number | null;
  antenna_port?: number | null;
  description?: string | null;
  metadata?: Record<string, unknown>;
  is_active?: boolean;
}

export interface Pagination {
  page: number;
  per_page: number;
  total: number;
}

export interface ScanDeviceResponse {
  data: ScanDevice;
}

export interface ListScanDevicesResponse {
  data: ScanDevice[];
  pagination: Pagination;
}

export interface ScanPointResponse {
  data: ScanPoint;
}

export interface ListScanPointsResponse {
  data: ScanPoint[];
}

/**
 * Reader configuration via the MQTT-RPC contract (TRA-993).
 *
 * The backend brokers a request/response RPC to a fixed reader's agent. The GET
 * returns both the reader's self-described capabilities (what knobs exist and
 * their bounds) and its current config; the PATCH pushes a new transmit-power
 * map and is applied on the reader's next inventory cycle.
 *
 * The UI is capabilities-driven: it renders exactly `capabilities.antennas`
 * sliders bounded by `capabilities.tx_power.{min,max}_dbm`, never inferring
 * antennas from scan points.
 */
export interface ReaderTxPowerCap {
  min_dbm: number;
  max_dbm: number;
  per_antenna: boolean;
}

export interface ReaderCapabilities {
  contract_version: string;
  reader_model: string;
  antennas: number;
  tx_power: ReaderTxPowerCap;
  supports: string[];
  unsupported: string[];
  daemon?: DaemonInfo;
}

// The on-reader daemon's own version and its last remote update (TRA-1317).
// `pending`: the new build is running but has not committed yet; the reader's
// rollback guard is still armed.
export type DaemonUpdateState =
  | 'downloading'
  | 'installing'
  | 'pending'
  | 'committed'
  | 'rolled_back'
  | 'failed'
  // The target never committed and the reader had no other version to roll
  // back to, so the target is still running with no rollback armed.
  | 'unguarded';

export interface DaemonUpdateInfo {
  state: DaemonUpdateState;
  /** The version the update was aimed at (for a manual rollback: the version left). */
  target?: string;
  /** Why it failed or rolled back, e.g. crash_loop, no_commit, sha256 mismatch. */
  error?: string;
  at?: string;
}

export interface DaemonInfo {
  version: string;
  update?: DaemonUpdateInfo;
}

export interface ReaderSoftware {
  /** Null for a daemon too old to report its version. */
  daemon: DaemonInfo | null;
  supports_update: boolean;
  supports_reboot: boolean;
  supports_shutdown: boolean;
}

export interface ReaderSoftwareResponse {
  data: ReaderSoftware;
}

export interface StartReaderUpdateResponse {
  data: { accepted: boolean; from: string; to: string };
}

/** A clean reboot, or a clean power-off that needs someone on site to undo. */
export type ReaderPowerAction = 'reboot' | 'shutdown';

export interface ReaderPowerResponse {
  /** The reader acknowledged; it acts in_ms later and goes offline. */
  data: { action: ReaderPowerAction; in_ms: number };
}

/**
 * What an antenna's canary tag says. `unknown`: it stopped, but so did the whole
 * reader, so it says nothing about this antenna.
 */
export type CanaryState = 'none' | 'live' | 'silent' | 'unknown' | 'off';

/** The latest read on an antenna of a tag that belongs to a location. */
export interface CanarySighting {
  tag_id: number;
  location_id: number;
  location_name: string;
  last_seen_at: string;
  rssi?: number;
}

export interface AntennaCanary {
  scan_point_id: number;
  antenna_port: number;
  state: CanaryState;
  canary?: CanarySighting;
  /** Tags of other locations read here: the mapping or the tag is wrong. */
  mismatches: CanarySighting[];
}

export interface ReaderCanaries {
  all_silent: boolean;
  reader_silent_since?: string;
  antennas: AntennaCanary[];
}

export interface ReaderCanariesResponse {
  data: ReaderCanaries;
}

/** One antenna's enablement + transmit power. antenna is 1-based. */
export interface AntennaConfig {
  antenna: number;
  enabled: boolean;
  power_dbm: number;
}

export interface ReaderConfig {
  antennas?: AntennaConfig[];
  // read-only golden-config knobs (populated on GET; ignored on PATCH)
  dwell_ms?: number;
  dedup_window_ms?: number;
  rssi_gate_dbm?: number;
  antenna_differentiation?: boolean;
  region?: string;
  session?: number;
  q?: number;
  target?: number;
}

export interface ReaderConfigData {
  capabilities: ReaderCapabilities;
  config: ReaderConfig;
}

export interface ReaderConfigResponse {
  data: ReaderConfigData;
}

// A PATCH body is a partial ReaderConfig: send `antennas` for enablement/power,
// and/or the read-timing knobs. Omitted fields are left unchanged on the reader.
// rssi_gate_dbm is NOT settable (read-only).
export interface SetReaderConfigRequest {
  antennas?: AntennaConfig[];
  dwell_ms?: number;
  dedup_window_ms?: number;
  antenna_differentiation?: boolean;
}

/** Typed busy state parsed from a 409 reader_busy response. */
export interface ReaderBusy {
  held_by: string;
}

export interface SetReaderConfigResult {
  applied: string;
  effective_at?: string;
}

export interface SetReaderConfigResponse {
  data: SetReaderConfigResult;
}
