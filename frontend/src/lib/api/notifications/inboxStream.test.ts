import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { IDLE_TIMEOUT_MS, openInboxStream, parseInboxEvents, type InboxStreamHandle } from './inboxStream';

const frame = (name: string, data: unknown = {}) => `event: ${name}\ndata: ${JSON.stringify(data)}\n\n`;

describe('parseInboxEvents', () => {
  it('maps each event name', () => {
    const state = { buffer: '' };
    const text =
      frame('notification.created', { id: 1 }) +
      frame('notification.viewed', { id: 1 }) +
      frame('stream.evicted');
    expect(parseInboxEvents(state, text)).toEqual([
      { type: 'created' },
      { type: 'viewed' },
      { type: 'evicted' },
    ]);
  });

  it('maps an unknown name to other', () => {
    expect(parseInboxEvents({ buffer: '' }, frame('notification.deleted'))).toEqual([{ type: 'other' }]);
  });

  it('ignores heartbeat and comment frames', () => {
    const state = { buffer: '' };
    expect(parseInboxEvents(state, ': heartbeat\n\n:\n\n')).toEqual([]);
    expect(state.buffer).toBe('');
  });

  it('joins a frame split across chunks', () => {
    const state = { buffer: '' };
    const text = frame('notification.created', { id: 9 });
    expect(parseInboxEvents(state, text.slice(0, 10))).toEqual([]);
    expect(parseInboxEvents(state, text.slice(10, 25))).toEqual([]);
    expect(parseInboxEvents(state, text.slice(25))).toEqual([{ type: 'created' }]);
  });

  it('keeps a malformed payload as a hint without throwing', () => {
    const state = { buffer: '' };
    expect(() => parseInboxEvents(state, 'event: notification.created\ndata: {not json\n\n')).not.toThrow();
    expect(state.buffer).toBe('');
  });

  it('accepts CRLF line endings', () => {
    expect(parseInboxEvents({ buffer: '' }, 'event: notification.viewed\r\ndata: {}\r\n\r\n')).toEqual([
      { type: 'viewed' },
    ]);
  });
});

/** A response body whose chunks the test pushes by hand. */
function controlledBody() {
  const queue: string[] = [];
  let ended = false;
  let wake: (() => void) | null = null;
  const encoder = new TextEncoder();
  const reader = {
    read: async (): Promise<{ value?: Uint8Array; done: boolean }> => {
      while (queue.length === 0 && !ended) await new Promise<void>((r) => (wake = r));
      if (queue.length > 0) return { value: encoder.encode(queue.shift()), done: false };
      return { done: true };
    },
  };
  const poke = () => {
    const w = wake;
    wake = null;
    w?.();
  };
  return {
    body: { getReader: () => reader },
    push: (s: string) => {
      queue.push(s);
      poke();
    },
    end: () => {
      ended = true;
      poke();
    },
  };
}

const ok = (body: unknown) => ({ status: 200, ok: true, body });

describe('openInboxStream', () => {
  const fetchMock = vi.fn();
  let handle: InboxStreamHandle | null = null;
  let token = 'old';
  const cb = {
    onUnauthorized: vi.fn(async () => {
      token = 'new';
      return true;
    }),
    onOpen: vi.fn(),
    onEvents: vi.fn(),
    onDown: vi.fn(),
    onEvicted: vi.fn(),
  };
  const open = () => {
    handle = openInboxStream({ baseURL: '/api/v1', getToken: () => token, ...cb });
  };
  const flush = () => vi.advanceTimersByTimeAsync(0);
  const authOf = (call: number) =>
    (fetchMock.mock.calls[call][1] as { headers: Record<string, string> }).headers.Authorization;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    fetchMock.mockReset();
    token = 'old';
    vi.stubGlobal('fetch', fetchMock);
  });

  afterEach(() => {
    handle?.close();
    handle = null;
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it('opens with the bearer and reports events once per chunk', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/v1/notification-inbox/stream',
      expect.objectContaining({
        headers: { Accept: 'text/event-stream', Authorization: 'Bearer old' },
      })
    );
    expect(cb.onOpen).toHaveBeenCalledTimes(1);

    b.push(': heartbeat\n\n');
    await flush();
    expect(cb.onEvents).not.toHaveBeenCalled();

    b.push(frame('notification.created') + frame('notification.viewed'));
    await flush();
    expect(cb.onEvents).toHaveBeenCalledTimes(1);
    expect(cb.onEvents).toHaveBeenCalledWith([{ type: 'created' }, { type: 'viewed' }]);
  });

  it('retries at once with the refreshed token after a 401', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValueOnce({ status: 401, ok: false, body: null }).mockResolvedValue(ok(b.body));
    open();
    await flush();
    expect(cb.onUnauthorized).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(authOf(0)).toBe('Bearer old');
    expect(authOf(1)).toBe('Bearer new');
    expect(cb.onOpen).toHaveBeenCalledTimes(1);
    expect(cb.onDown).not.toHaveBeenCalled();
  });

  it('backs off when the refreshed token is refused too', async () => {
    fetchMock.mockResolvedValue({ status: 401, ok: false, body: null });
    open();
    await flush();
    expect(cb.onUnauthorized).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(cb.onDown).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(999);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    // After the backoff: one more refresh and retry, then back off again (2 s).
    await vi.advanceTimersByTimeAsync(1);
    expect(fetchMock).toHaveBeenCalledTimes(4);
    expect(cb.onUnauthorized).toHaveBeenCalledTimes(2);
    expect(cb.onDown).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1999);
    expect(fetchMock).toHaveBeenCalledTimes(4);
  });

  it('stops for good on stream.evicted', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    b.push(frame('notification.created') + frame('stream.evicted'));
    await flush();
    expect(cb.onEvents).toHaveBeenCalledWith([{ type: 'created' }]);
    expect(cb.onEvicted).toHaveBeenCalledTimes(1);
    expect(cb.onDown).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('reports a clean body end as down and reconnects after 1 s', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    b.end();
    await flush();
    expect(cb.onDown).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(999);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    fetchMock.mockResolvedValue(ok(controlledBody().body));
    await vi.advanceTimersByTimeAsync(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('doubles the backoff and caps it at 15 s', async () => {
    fetchMock.mockRejectedValue(new Error('offline'));
    open();
    await flush();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    // 1, 2, 4, 8 s, then 15 s twice
    for (const [wait, calls] of [
      [1000, 2],
      [2000, 3],
      [4000, 4],
      [8000, 5],
      [15_000, 6],
      [15_000, 7],
    ]) {
      await vi.advanceTimersByTimeAsync(wait - 1);
      expect(fetchMock).toHaveBeenCalledTimes(calls - 1);
      await vi.advanceTimersByTimeAsync(1);
      expect(fetchMock).toHaveBeenCalledTimes(calls);
    }
    expect(cb.onDown).toHaveBeenCalledTimes(7);
  });

  it('resets the backoff after a connection that stayed up', async () => {
    fetchMock.mockRejectedValueOnce(new Error('offline')).mockRejectedValueOnce(new Error('offline'));
    const b = controlledBody();
    fetchMock.mockResolvedValueOnce(ok(b.body));
    open();
    await vi.advanceTimersByTimeAsync(3000); // 1 s + 2 s
    expect(cb.onOpen).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(30_000);
    b.end();
    await flush();
    fetchMock.mockResolvedValue(ok(controlledBody().body));
    await vi.advanceTimersByTimeAsync(1000);
    expect(fetchMock).toHaveBeenCalledTimes(4);
  });

  it('keeps backing off when connections open and end at once', async () => {
    fetchMock.mockImplementation(async () => {
      const b = controlledBody();
      b.end();
      return ok(b.body);
    });
    open();
    await flush();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1000);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1999);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1);
    expect(fetchMock).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(4000);
    expect(fetchMock).toHaveBeenCalledTimes(4);
    expect(cb.onOpen).toHaveBeenCalledTimes(4);
  });

  it('close() aborts the request and stops reconnecting', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    const signal = (fetchMock.mock.calls[0][1] as { signal: AbortSignal }).signal;
    handle?.close();
    expect(signal.aborted).toBe(true);
    b.end();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(cb.onDown).not.toHaveBeenCalled();
    expect(cb.onEvicted).not.toHaveBeenCalled();
  });

  it('close() during the backoff stops the pending reconnect', async () => {
    fetchMock.mockRejectedValue(new Error('offline'));
    open();
    await flush();
    handle?.close();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('aborts a stream that opens and then goes silent, and reconnects', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    expect(cb.onOpen).toHaveBeenCalledTimes(1);
    const signal = (fetchMock.mock.calls[0][1] as { signal: AbortSignal }).signal;
    await vi.advanceTimersByTimeAsync(IDLE_TIMEOUT_MS - 1);
    expect(cb.onDown).not.toHaveBeenCalled();
    expect(signal.aborted).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(signal.aborted).toBe(true);
    expect(cb.onDown).toHaveBeenCalledTimes(1);
    expect(cb.onDown).toHaveBeenCalledWith(new Error('stream idle'));
    fetchMock.mockResolvedValue(ok(controlledBody().body));
    await vi.advanceTimersByTimeAsync(1000);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(cb.onOpen).toHaveBeenCalledTimes(2);
  });

  it('counts heartbeat pings as traffic', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    for (let i = 0; i < 6; i++) {
      await vi.advanceTimersByTimeAsync(20_000);
      b.push(': ping\n\n');
      await flush();
    }
    // 120 s up, well past the idle timeout, and never torn down.
    expect(cb.onDown).not.toHaveBeenCalled();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    // Silence after the last ping still trips it.
    await vi.advanceTimersByTimeAsync(IDLE_TIMEOUT_MS);
    expect(cb.onDown).toHaveBeenCalledTimes(1);
  });

  it('close() while idle leaves no timer running', async () => {
    const b = controlledBody();
    fetchMock.mockResolvedValue(ok(b.body));
    open();
    await flush();
    await vi.advanceTimersByTimeAsync(IDLE_TIMEOUT_MS / 2);
    handle?.close();
    await flush();
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(IDLE_TIMEOUT_MS * 2);
    expect(cb.onDown).not.toHaveBeenCalled();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
