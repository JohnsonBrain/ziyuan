// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
  SSEClientManager,
  createSSEManager,
  sseReconnectDelayMs,
  SSE_RECONNECT_BASE_MS,
  SSE_RECONNECT_MAX_MS,
} from './sseClient';

class MockEventSource {
  static CLOSED = 2;
  static OPEN = 1;
  static CONNECTING = 0;
  static instances: MockEventSource[] = [];

  url: string;
  readyState = MockEventSource.CONNECTING;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  private listeners = new Map<string, Array<(e: MessageEvent) => void>>();

  constructor(url: string) {
    this.url = url;
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, cb: (e: MessageEvent) => void) {
    const arr = this.listeners.get(type) ?? [];
    arr.push(cb);
    this.listeners.set(type, arr);
  }

  close() {
    this.readyState = MockEventSource.CLOSED;
  }

  emit(type: string, data?: unknown) {
    (this.listeners.get(type) ?? []).forEach((cb) =>
      cb({ data: JSON.stringify(data) } as MessageEvent)
    );
  }
}

const opts = {
  baseUrl: '/api',
  getAuthHeaders: () => ({ Authorization: 'Bearer tok' }),
  checkAuthError: () => {},
};

// jsdom in this project has no localStorage; provide an in-memory stand-in.
function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    getItem: (key) => (data.has(key) ? data.get(key)! : null),
    setItem: (key, value) => {
      data.set(key, String(value));
    },
    removeItem: (key) => {
      data.delete(key);
    },
    clear: () => {
      data.clear();
    },
    key: (index) => Array.from(data.keys())[index] ?? null,
    get length() {
      return data.size;
    },
  } as Storage;
}

const memoryStorage = createMemoryStorage();

function ticketResponse(ticket: string) {
  return { ok: true, status: 200, json: async () => ({ code: 200, data: { ticket } }) };
}

describe('sseReconnectDelayMs', () => {
  it('grows exponentially from the base delay', () => {
    expect(sseReconnectDelayMs(0, () => 0)).toBe(SSE_RECONNECT_BASE_MS);
    expect(sseReconnectDelayMs(1, () => 0)).toBe(SSE_RECONNECT_BASE_MS * 2);
    expect(sseReconnectDelayMs(3, () => 0)).toBe(SSE_RECONNECT_BASE_MS * 8);
  });

  it('caps at the maximum delay', () => {
    expect(sseReconnectDelayMs(20, () => 0)).toBe(SSE_RECONNECT_MAX_MS);
    expect(sseReconnectDelayMs(20, () => 1)).toBe(SSE_RECONNECT_MAX_MS);
    expect(sseReconnectDelayMs(-1, () => 0)).toBe(SSE_RECONNECT_BASE_MS);
  });

  it('adds up to 20% jitter', () => {
    expect(sseReconnectDelayMs(0, () => 1)).toBe(Math.round(SSE_RECONNECT_BASE_MS * 1.2));
  });
});

describe('SSEClientManager', () => {
  let fetchMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    MockEventSource.instances = [];
    vi.stubGlobal('EventSource', MockEventSource);
    vi.stubGlobal('localStorage', memoryStorage);
    memoryStorage.setItem('zy_auth_token', 'tok');
    fetchMock = vi.fn().mockResolvedValue(ticketResponse('tk-1'));
    vi.stubGlobal('fetch', fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    memoryStorage.clear();
  });

  it('mints a ticket, connects, and forwards events', async () => {
    const manager = new SSEClientManager(opts);
    const received: unknown[] = [];
    const unsubscribe = manager.subscribe((e) => received.push(e));

    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(1));
    const es = MockEventSource.instances[0];
    expect(es.url).toBe('/api/download/events?ticket=tk-1');

    es.onopen?.();
    es.emit('download_progress', { id: 'task-1' });
    expect(received).toEqual([{ id: 'task-1' }]);

    unsubscribe();
    expect(es.readyState).toBe(MockEventSource.CLOSED);
  });

  it('reconnects with backoff, and online retries immediately', async () => {
    const manager = createSSEManager(opts);
    const unsubscribe = manager.subscribe(() => {});

    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(1));
    const es = MockEventSource.instances[0];

    const timeoutSpy = vi.spyOn(window, 'setTimeout');
    es.readyState = MockEventSource.CLOSED;
    es.onerror?.();

    const timeoutCalls = timeoutSpy.mock.calls;
    const delay = timeoutCalls[timeoutCalls.length - 1]?.[1];
    expect(delay).toBeGreaterThanOrEqual(SSE_RECONNECT_BASE_MS);
    expect(delay).toBeLessThanOrEqual(Math.round(SSE_RECONNECT_BASE_MS * 1.2));

    const callsBefore = fetchMock.mock.calls.length;
    window.dispatchEvent(new Event('online'));

    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(2));
    expect(fetchMock.mock.calls.length).toBeGreaterThan(callsBefore);
    unsubscribe();
  });

  it('closes the old stream when another tab clears storage', async () => {
    const manager = createSSEManager(opts);
    const unsubscribe = manager.subscribe(() => {});
    await vi.waitFor(() => expect(MockEventSource.instances).toHaveLength(1));
    memoryStorage.clear();
    window.dispatchEvent(new StorageEvent('storage', { key: null }));
    expect(MockEventSource.instances[0].readyState).toBe(MockEventSource.CLOSED);
    unsubscribe();
  });

  it('replaces a failed connection even while EventSource is retrying the consumed ticket', async () => {
    const manager = new SSEClientManager(opts);
    const unsubscribe = manager.subscribe(() => {});
    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(1));
    const source = MockEventSource.instances[0];
    source.readyState = MockEventSource.CONNECTING;
    source.onerror?.();
    expect(source.readyState).toBe(MockEventSource.CLOSED);
    manager.handleOnline();
    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(2));
    unsubscribe();
  });

  it('does not let a delayed auth probe close the next account connection', async () => {
    const manager = new SSEClientManager(opts);
    const unsubscribe = manager.subscribe(() => {});
    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(1));
    let resolveProbe!: (value: unknown) => void;
    fetchMock.mockReturnValueOnce(new Promise((resolve) => { resolveProbe = resolve; }));
    const oldSource = MockEventSource.instances[0];
    oldSource.readyState = MockEventSource.CLOSED;
    oldSource.onerror?.();
    memoryStorage.setItem('zy_auth_token', 'next-account');
    manager.refreshTokenConnection();
    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(2));
    const currentSource = MockEventSource.instances[1];
    currentSource.readyState = MockEventSource.OPEN;
    resolveProbe({ status: 401, json: async () => ({ code: 401 }) });
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    expect(currentSource.readyState).toBe(MockEventSource.OPEN);
    unsubscribe();
  });

  it('retires an outstanding ticket request when its last listener unsubscribes', async () => {
    let resolveTicket!: (value: unknown) => void;
    fetchMock.mockReturnValueOnce(new Promise((resolve) => { resolveTicket = resolve; }));
    const manager = new SSEClientManager(opts);
    const oldListener = vi.fn();
    const unsubscribe = manager.subscribe(oldListener);
    unsubscribe();
    const currentListener = vi.fn();
    const unsubscribeCurrent = manager.subscribe(currentListener);
    await vi.waitFor(() => expect(MockEventSource.instances.length).toBe(1));
    const currentSource = MockEventSource.instances[0];
    resolveTicket(ticketResponse('retired-ticket'));
    await Promise.resolve();
    await Promise.resolve();
    expect(MockEventSource.instances.length).toBe(1);
    expect(currentSource.url).not.toContain('retired-ticket');
    unsubscribeCurrent();
  });
});
