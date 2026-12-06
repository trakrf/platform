/**
 * The location map's live stream (TRA-1430): GET /location-maps/{id}/stream.
 * A `snapshot` frame of every asset in the map's subtree on connect, then a
 * `record` frame per change. Consumed over fetch + ReadableStream, the pattern
 * of lib/readerfeed/stream.ts, because EventSource cannot send the bearer.
 * Reconnects with backoff; each connect starts from a fresh snapshot.
 */

import type { LiveRecord } from '@/types/locationMaps';

export type MapStreamFrame = { type: 'snapshot'; records: LiveRecord[] } | { type: 'record'; record: LiveRecord };

function toFrame(type: string, data: unknown): MapStreamFrame | null {
  const d = data as Record<string, unknown>;
  if (type === 'snapshot' && Array.isArray(d.records)) return { type, records: d.records as LiveRecord[] };
  if (type === 'record' && typeof d.asset_id === 'number') return { type, record: data as LiveRecord };
  return null;
}

/** Feed raw SSE text; returns the complete frames. Heartbeats, unknown and
 *  malformed frames are dropped; a partial frame stays buffered. Never throws. */
export function parseMapFrames(state: { buffer: string }, chunk: string): MapStreamFrame[] {
  state.buffer += chunk;
  const frames: MapStreamFrame[] = [];
  let sep: number;
  while ((sep = state.buffer.indexOf('\n\n')) !== -1) {
    const raw = state.buffer.slice(0, sep);
    state.buffer = state.buffer.slice(sep + 2);
    let type = '';
    let data = '';
    for (const line of raw.split('\n')) {
      if (line.startsWith('event:')) type = line.slice(6).trim();
      else if (line.startsWith('data:')) data = line.slice(5).trim();
    }
    if (!type || !data) continue;
    try {
      const f = toFrame(type, JSON.parse(data));
      if (f) frames.push(f);
    } catch {
      // malformed frame; skip
    }
  }
  return frames;
}

const INITIAL_BACKOFF_MS = 1000;
const MAX_BACKOFF_MS = 15_000;

export function openLocationMapStream(opts: {
  baseURL: string;
  locationId: number;
  getToken: () => string | null;
  onUnauthorized: () => Promise<boolean>;
  onOpen: () => void;
  onFrames: (frames: MapStreamFrame[]) => void;
  onError: (err: unknown) => void;
}): { close: () => void } {
  let closed = false;
  let controller: AbortController | null = null;
  let backoff = INITIAL_BACKOFF_MS;

  const run = async () => {
    while (!closed) {
      controller = new AbortController();
      const state = { buffer: '' };
      try {
        const token = opts.getToken();
        const resp = await fetch(`${opts.baseURL}/location-maps/${opts.locationId}/stream`, {
          headers: { Accept: 'text/event-stream', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
          signal: controller.signal,
        });
        if (resp.status === 401) {
          if (!(await opts.onUnauthorized())) throw new Error('unauthorized');
          continue; // retry at once with the refreshed token
        }
        if (!resp.ok || !resp.body) throw new Error(`stream HTTP ${resp.status}`);
        opts.onOpen();
        backoff = INITIAL_BACKOFF_MS;
        const reader = resp.body.getReader();
        const decoder = new TextDecoder();
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          const frames = parseMapFrames(state, decoder.decode(value, { stream: true }));
          if (frames.length > 0) opts.onFrames(frames);
        }
        throw new Error('stream ended');
      } catch (err) {
        if (closed) return;
        opts.onError(err);
      }
      await new Promise((r) => setTimeout(r, backoff));
      backoff = Math.min(backoff * 2, MAX_BACKOFF_MS);
    }
  };
  void run();

  return {
    close: () => {
      closed = true;
      controller?.abort();
    },
  };
}
