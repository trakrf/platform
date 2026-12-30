/**
 * The in-app inbox's live stream: GET /notification-inbox/stream. Each frame
 * is a hint that the inbox changed; the consumer refetches the list rather
 * than trusting the payload. Consumed over fetch + ReadableStream, the pattern
 * of lib/api/locationMaps/stream.ts, because EventSource cannot send the
 * bearer. Reconnects with backoff, except after `stream.evicted`: the server
 * replaced this subscriber and a reconnect would only evict the newer one.
 */

export type InboxStreamEvent = { type: 'created' | 'viewed' | 'evicted' | 'other' };

const EVENT_TYPES: Record<string, InboxStreamEvent['type']> = {
  'notification.created': 'created',
  'notification.viewed': 'viewed',
  'stream.evicted': 'evicted',
};

/** Feed raw SSE text; returns the events in the complete frames. Comment and
 *  heartbeat frames yield nothing; a partial frame stays buffered. Data is
 *  never parsed, so a malformed payload cannot throw. */
export function parseInboxEvents(state: { buffer: string }, chunk: string): InboxStreamEvent[] {
  state.buffer += chunk.replace(/\r\n?/g, '\n');
  const events: InboxStreamEvent[] = [];
  let sep: number;
  while ((sep = state.buffer.indexOf('\n\n')) !== -1) {
    const raw = state.buffer.slice(0, sep);
    state.buffer = state.buffer.slice(sep + 2);
    let name = '';
    let hasData = false;
    for (const line of raw.split('\n')) {
      if (line.startsWith('event:')) name = line.slice(6).trim();
      else if (line.startsWith('data:')) hasData = true;
    }
    if (!name && !hasData) continue; // comment or heartbeat
    events.push({ type: EVENT_TYPES[name] ?? 'other' });
  }
  return events;
}

const INITIAL_BACKOFF_MS = 1000;
const MAX_BACKOFF_MS = 15_000;
// A connection that stayed up this long was healthy, so the backoff starts over.
// Resetting on open instead would let a server that accepts and closes at once
// drive a reconnect, and a refetch, every second.
const HEALTHY_MS = 30_000;
/** No bytes for this long means the connection is dead even if it never closed:
 *  the attempt is aborted and goes down the onDown + backoff path. The server
 *  sends a `: ping` comment every 20 s, and any bytes, pings included, count. */
export const IDLE_TIMEOUT_MS = 45_000;

export interface InboxStreamHandle {
  close: () => void;
}

export function openInboxStream(opts: {
  baseURL: string;
  getToken: () => string | null;
  onUnauthorized: () => Promise<boolean>;
  onOpen: () => void;
  /** Once per received chunk that holds events; never holds `evicted`. */
  onEvents: (events: InboxStreamEvent[]) => void;
  /** The connection failed or ended; a reconnect follows after the backoff. */
  onDown: (err: unknown) => void;
  /** The server closed this stream for good; no reconnect follows. */
  onEvicted: () => void;
}): InboxStreamHandle {
  let closed = false;
  let controller: AbortController | null = null;
  let backoff = INITIAL_BACKOFF_MS;
  // One immediate retry per refresh: a second 401 in a row waits out the backoff.
  let refreshed = false;
  let idleTimer: ReturnType<typeof setTimeout> | null = null;
  // Rejects the current attempt's pending fetch or read: on idle, and on close()
  // so the loop exits even if the body ignores the abort.
  let interrupt: ((err: Error) => void) | null = null;

  const clearIdle = () => {
    if (idleTimer !== null) clearTimeout(idleTimer);
    idleTimer = null;
  };

  const run = async () => {
    while (!closed) {
      const attempt = new AbortController();
      controller = attempt;
      const state = { buffer: '' };
      let openedAt: number | null = null;
      let fail: (err: Error) => void = () => {};
      const interrupted = new Promise<never>((_, reject) => (fail = reject));
      interrupted.catch(() => {}); // it may reject while nothing awaits it
      interrupt = fail;
      const armIdle = () => {
        clearIdle();
        idleTimer = setTimeout(() => {
          idleTimer = null;
          attempt.abort();
          fail(new Error('stream idle'));
        }, IDLE_TIMEOUT_MS);
      };
      try {
        armIdle();
        const token = opts.getToken();
        const resp = await Promise.race([
          fetch(`${opts.baseURL}/notification-inbox/stream`, {
            headers: { Accept: 'text/event-stream', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
            signal: attempt.signal,
          }),
          interrupted,
        ]);
        if (resp.status === 401) {
          if (refreshed || !(await opts.onUnauthorized())) {
            refreshed = false;
            throw new Error('unauthorized');
          }
          refreshed = true;
          continue; // retry at once with the refreshed token
        }
        refreshed = false;
        if (!resp.ok || !resp.body) throw new Error(`stream HTTP ${resp.status}`);
        opts.onOpen();
        openedAt = Date.now();
        armIdle();
        const reader = resp.body.getReader();
        const decoder = new TextDecoder();
        for (;;) {
          const { value, done } = await Promise.race([reader.read(), interrupted]);
          if (done) break;
          armIdle();
          const events = parseInboxEvents(state, decoder.decode(value, { stream: true }));
          const hints = events.filter((e) => e.type !== 'evicted');
          if (hints.length > 0) opts.onEvents(hints);
          if (hints.length < events.length) {
            closed = true;
            attempt.abort();
            opts.onEvicted();
            return;
          }
        }
        throw new Error('stream ended');
      } catch (err) {
        if (closed) return;
        opts.onDown(err);
      } finally {
        clearIdle();
        interrupt = null;
      }
      if (openedAt !== null && Date.now() - openedAt >= HEALTHY_MS) backoff = INITIAL_BACKOFF_MS;
      await new Promise((r) => setTimeout(r, backoff));
      backoff = Math.min(backoff * 2, MAX_BACKOFF_MS);
    }
  };
  void run();

  return {
    close: () => {
      closed = true;
      clearIdle();
      controller?.abort();
      interrupt?.(new Error('closed'));
    },
  };
}
