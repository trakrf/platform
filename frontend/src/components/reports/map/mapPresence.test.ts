import { describe, expect, it } from 'vitest';
import type { LiveRecord, MapOccupant, MapPresence } from '@/types/locationMaps';
import type { Location } from '@/types/locations';
import { dataUrlToBase64, parseMapFrames } from '@/lib/api/locationMaps';
import {
  applyFrame,
  buildPresence,
  descendantsOf,
  dropIfNotHeard,
  filterPresence,
  pinPercentFromClick,
} from './mapPresence';

const occ = (asset_id: number, name: string, is_person: boolean): MapOccupant => ({
  asset_id,
  name,
  external_key: `K-${asset_id}`,
  is_person,
  location_id: 3,
  location_name: 'Room A',
  last_seen: '2026-11-27T12:00:00Z',
  fading: false,
});

const presence: MapPresence = {
  zones: [
    { location_id: 3, name: 'Room A', x_pct: 10, y_pct: 10, uncertain: false, occupants: [occ(1, 'Alice badge', true), occ(2, 'Forklift', false)] },
    { location_id: 4, name: 'Room B', x_pct: 90, y_pct: 10, uncertain: false, occupants: [occ(3, 'Bob badge', true)] },
  ],
  unplaced: [occ(4, 'Pallet 7', false)],
};

const loc = (id: number, parent_id: number | null, name: string) =>
  ({ id, parent_id, name, external_key: name }) as unknown as Location;

const rec = (asset_id: number, location_id: number, over: Partial<LiveRecord> = {}): LiveRecord => ({
  kind: 'position',
  asset_id,
  observed_at: '2026-11-27T12:00:00Z',
  source: 'rssi_arbiter',
  location_id,
  confidence: 1,
  stored_location_id: null,
  name: `Asset ${asset_id}`,
  external_key: `K-${asset_id}`,
  is_person: false,
  ...over,
});

describe('buildPresence', () => {
  // site(1) > floor(2) > roomA(3) > cupboard(5), floor(2) > roomB(4); 9 is elsewhere.
  const locations = [loc(1, null, 'Site'), loc(2, 1, 'Floor'), loc(3, 2, 'Room A'), loc(4, 2, 'Room B'), loc(5, 3, 'Cupboard'), loc(9, null, 'Other')];
  const pins = [
    { location_id: 3, x_pct: 20, y_pct: 30 },
    { location_id: 4, x_pct: 70, y_pct: 30 },
  ];
  const now = Date.parse('2026-11-27T12:00:00Z');
  const build = (records: LiveRecord[], seenWithin = 3600) =>
    buildPresence(1, pins, locations, new Map(records.map((r) => [r.asset_id, r])), seenWithin, now);

  it('rolls each record up to its nearest pinned ancestor, listing the unplaced', () => {
    const p = build([
      rec(100, 3),
      rec(101, 5, { is_person: true }),
      rec(102, 2),
      rec(103, 9),
      rec(104, 1),
    ]);
    expect(p.zones.map((z) => z.name)).toEqual(['Room A', 'Room B']);
    expect(p.zones[0].occupants.map((o) => o.asset_id)).toEqual([100, 101]);
    expect(p.zones[0].occupants[1]).toMatchObject({ location_id: 5, location_name: 'Cupboard', is_person: true, last_seen: null });
    expect(p.zones[1].occupants).toEqual([]);
    expect(p.unplaced.map((o) => o.asset_id)).toEqual([102, 104]);
  });

  it('shades both rooms when an alternate room is reported', () => {
    const p = build([rec(100, 5, { alternate_location_id: 4, confidence: 0.3 })]);
    expect(p.zones.map((z) => z.uncertain)).toEqual([true, true]);
    expect(build([rec(100, 3)]).zones.map((z) => z.uncertain)).toEqual([false, false]);
  });

  it('shows a not-heard asset fading, with when it was last heard', () => {
    const p = build([rec(100, 3, { kind: 'not_heard', last_heard_at: '2026-11-27T11:59:00Z' })]);
    expect(p.zones[0].occupants[0]).toMatchObject({ fading: true, last_seen: '2026-11-27T11:59:00Z' });
  });

  it('drops stored-room fallbacks older than seen-within, never live records', () => {
    const old = '2026-11-27T10:00:00Z';
    const records = [rec(100, 3, { source: 'stored', confidence: 0, observed_at: old }), rec(101, 3, { observed_at: old })];
    expect(build(records).zones[0].occupants.map((o) => o.asset_id)).toEqual([101]);
    expect(build(records, 0).zones[0].occupants.map((o) => o.asset_id)).toEqual([100, 101]);
    expect(build(records, 0).zones[0].occupants[0].last_seen).toBe(old);
  });

  it('survives a parent cycle', () => {
    const cyc = [loc(1, null, 'Site'), loc(2, 3, 'A'), loc(3, 2, 'B')];
    expect(buildPresence(1, [], cyc, new Map([[7, rec(7, 2)]]), 0, now).unplaced).toEqual([]);
  });
});

describe('applyFrame', () => {
  it('replaces everything on a snapshot and upserts on a record', () => {
    let m = applyFrame(new Map(), { type: 'snapshot', records: [rec(1, 3), rec(2, 4)] });
    m = applyFrame(m, { type: 'record', record: rec(1, 4) });
    expect([...m.values()].map((r) => [r.asset_id, r.location_id])).toEqual([[1, 4], [2, 4]]);
    m = applyFrame(m, { type: 'snapshot', records: [rec(3, 3)] });
    expect([...m.keys()]).toEqual([3]);
  });

  it('removes a not-heard asset only if it has not been heard again', () => {
    const gone = applyFrame(new Map(), { type: 'record', record: rec(1, 3, { kind: 'not_heard' }) });
    expect(dropIfNotHeard(gone, 1).size).toBe(0);
    const back = applyFrame(gone, { type: 'record', record: rec(1, 4) });
    expect(dropIfNotHeard(back, 1)).toBe(back);
  });
});

describe('parseMapFrames', () => {
  it('parses snapshot and record frames across chunks, skipping heartbeats and junk', () => {
    const state = { buffer: '' };
    const snap = `event: snapshot\ndata: ${JSON.stringify({ map_location_id: 1, records: [rec(1, 3)] })}\n\n`;
    const one = `event: record\ndata: ${JSON.stringify(rec(1, 4))}\n\n`;
    expect(parseMapFrames(state, ': ping\n\n' + snap.slice(0, 10))).toEqual([]);
    const frames = parseMapFrames(state, snap.slice(10) + one + 'event: record\ndata: {oops\n\nevent: other\ndata: {}\n\n');
    expect(frames).toEqual([
      { type: 'snapshot', records: [rec(1, 3)] },
      { type: 'record', record: rec(1, 4) },
    ]);
  });
});

describe('filterPresence', () => {
  it('keeps everyone for all + empty query', () => {
    expect(filterPresence(presence, { kind: 'all', q: '' })).toEqual(presence);
  });

  it('filters people and assets, in zones and unplaced', () => {
    const people = filterPresence(presence, { kind: 'people', q: '' });
    expect(people.zones[0].occupants.map((o) => o.asset_id)).toEqual([1]);
    expect(people.zones[1].occupants.map((o) => o.asset_id)).toEqual([3]);
    expect(people.unplaced).toEqual([]);

    const assets = filterPresence(presence, { kind: 'assets', q: '' });
    expect(assets.zones[0].occupants.map((o) => o.asset_id)).toEqual([2]);
    expect(assets.unplaced.map((o) => o.asset_id)).toEqual([4]);
  });

  it('matches the query case-insensitively on name or external key, keeping every zone', () => {
    const q = filterPresence(presence, { kind: 'all', q: 'BADGE' });
    expect(q.zones).toHaveLength(2);
    expect(q.zones[0].occupants.map((o) => o.asset_id)).toEqual([1]);
    expect(filterPresence(presence, { kind: 'all', q: 'k-4' }).unplaced).toHaveLength(1);
  });
});

describe('pinPercentFromClick', () => {
  const rect = { left: 100, top: 50, width: 400, height: 200 };
  it('converts to percent, rounded to 2 dp', () => {
    expect(pinPercentFromClick(rect, 200, 100)).toEqual({ x_pct: 25, y_pct: 25 });
    expect(pinPercentFromClick(rect, 101, 51)).toEqual({ x_pct: 0.25, y_pct: 0.5 });
  });
  it('clamps to 0..100', () => {
    expect(pinPercentFromClick(rect, 0, 1000)).toEqual({ x_pct: 0, y_pct: 100 });
  });
});

describe('descendantsOf', () => {
  const all = [loc(1, null, 'Site'), loc(2, 1, 'Floor'), loc(3, 2, 'Room'), loc(9, null, 'Other')];
  it('returns every location below, not the root or unrelated ones', () => {
    expect(descendantsOf(1, all).map((l) => l.id)).toEqual([2, 3]);
    expect(descendantsOf(3, all)).toEqual([]);
  });
});

describe('dataUrlToBase64', () => {
  it('strips the data URL prefix', () => {
    expect(dataUrlToBase64('data:image/png;base64,iVBORw0')).toBe('iVBORw0');
    expect(dataUrlToBase64('iVBORw0')).toBe('iVBORw0');
  });
});
