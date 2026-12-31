// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('./sseClient', () => ({ createSSEManager: vi.fn(() => ({})) }));

function deferredResponse() {
  let resolve!: (value: Response) => void;
  const promise = new Promise<Response>((done) => { resolve = done; });
  return { promise, resolve };
}

function profileResponse(refreshedToken?: string) {
  return new Response(JSON.stringify({ code: 200, data: { id: 'alice', username: 'alice' } }), {
    headers: refreshedToken ? { 'x-refresh-token': refreshedToken } : {},
  });
}

describe('API session responses', () => {
  const stored = new Map<string, string>();
  const fetchMock = vi.fn();

  beforeEach(() => {
    vi.resetModules();
    stored.clear();
    stored.set('zy_auth_token', 'alice-token');
    fetchMock.mockReset();
    vi.stubGlobal('localStorage', {
      getItem: (key: string) => stored.get(key) ?? null,
      setItem: (key: string, value: string) => stored.set(key, value),
      removeItem: (key: string) => stored.delete(key),
    });
    vi.stubGlobal('fetch', fetchMock);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('sends a settings patch in one request and returns the applied values', async () => {
    const { api } = await import('./api');
    const data = { maxDownloadSpeedMB: 0, allowRegistration: false, maxConcurrentTasks: 20 };
    fetchMock.mockResolvedValueOnce(Response.json({ code: 200, data }));
    const changes = { maxDownloadSpeedMB: 0, allowRegistration: false };
    expect(await api.updateSettings(changes)).toEqual(data);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith('/api/settings', expect.objectContaining({
      method: 'PATCH', body: JSON.stringify(changes),
    }));
  });

  it('requests paged users and handles servers that still return all rows', async () => {
    const { api } = await import('./api');
    const rows = [{ username: 'alice', role: 'admin' }, { username: 'test_A', role: 'user' }, { username: 'test_B', role: 'user' }];
    const signal = new AbortController().signal;
    fetchMock.mockResolvedValueOnce(Response.json({ code: 200, data: rows }));
    const result = await api.getAdminUsers(2, 1, 'user', ' TEST_ ', signal);
    expect(fetchMock.mock.calls[0][0]).toBe('/api/admin/users?page=2&pageSize=1&role=user&q=TEST_');
    expect(fetchMock.mock.calls[0][1].signal).toBe(signal);
    expect(result).toEqual({ users: [rows[2]], page: 2, pageSize: 1, total: 2, counts: { all: 3, admin: 1, user: 2 } });
    fetchMock.mockResolvedValueOnce(Response.json({ code: 200, data: result }));
    expect(await api.getAdminUsers(2, 1, 'user', 'TEST_')).toEqual(result);
  });

  it('never turns an empty selection into a bulk action', async () => {
    const { api } = await import('./api');
    await expect(api.batchActionTasks('delete', [])).rejects.toThrow('选择');
    await expect(api.batchActionTasks('delete')).rejects.toThrow('选择');
    await expect(api.batchActionTasks('pause', [])).rejects.toThrow('选择');
    expect(fetchMock).not.toHaveBeenCalled();
    fetchMock.mockResolvedValue(Response.json({ code: 200, data: { affected: 0 } }));
    await api.batchActionTasks('pause');
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ action: 'pause', deleteFile: false });
  });

  it('keeps the browser fetch implementation unchanged', async () => {
    await import('./api');
    expect(window.fetch).toBe(fetchMock);
  });

  it.each([400, 401, 403, 429])('reports HTTP %i without triggering a second search', async status => {
    const { api } = await import('./api');
    const onError = vi.fn();
    fetchMock.mockResolvedValueOnce(Response.json({ message: '请求被拒绝' }, { status }));
    await api.searchVideosStream('show', { onBatch: vi.fn(), onError });
    expect(onError).toHaveBeenCalledWith(new Error('请求被拒绝'));
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('still rejects when the stream endpoint is unavailable or no error handler was supplied', async () => {
    const { api } = await import('./api');
    const onError = vi.fn();
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 404 }));
    await expect(api.searchVideosStream('show', { onBatch: vi.fn(), onError })).rejects.toThrow('404');
    expect(onError).not.toHaveBeenCalled();
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 429 }));
    await expect(api.searchVideosStream('show', { onBatch: vi.fn() })).rejects.toThrow('429');
  });

  it('reports a truncated search stream so the page can fall back', async () => {
    const { api } = await import('./api');
    fetchMock.mockResolvedValueOnce(new Response('event: batch\ndata: {"items":[]}\n\n'));
    await expect(api.searchVideosStream('show', { onBatch: vi.fn() })).rejects.toThrow('提前中断');
  });

  it('accepts CRLF and split UTF-8 characters across stream chunks', async () => {
    const { api } = await import('./api');
    const onBatch = vi.fn();
    const onDone = vi.fn();
    const bytes = new TextEncoder().encode('event: batch\r\ndata: {"source":"测试"}\r\n\r\nevent: done\r\ndata: {"total":1}');
    fetchMock.mockResolvedValueOnce(new Response(new ReadableStream({
      start(controller) {
        for (const byte of bytes) controller.enqueue(Uint8Array.of(byte));
        controller.close();
      },
    })));
    await api.searchVideosStream('show', { onBatch, onDone });
    expect(onBatch).toHaveBeenCalledWith({ source: '测试' });
    expect(onDone).toHaveBeenCalledWith({ total: 1 });
  });

  it('only releases a multi-request merge after submitting the last episode', async () => {
    const { api } = await import('./api');
    const episodes = Array.from({ length: 151 }, (_, index) => ({
      name: String(index), url: `https://example.org/${index}.mp4`,
    }));
    fetchMock.mockImplementation(async () => Response.json({ code: 200, data: [{ id: 'task' }] }));
    const tasks = await api.createDownloadTasks('show', 'source', episodes, true);
    const [first, last] = fetchMock.mock.calls.map(([, init]) => JSON.parse(init.body));
    expect(first.episodes).toHaveLength(150);
    expect(first.moreEpisodes).toBe(true);
    expect(last.episodes).toEqual(episodes.slice(150));
    expect(last.moreEpisodes).toBe(false);
    expect(last.autoMergeBatchId).toBeTruthy();
    expect(first.autoMergeBatchId).toBe(last.autoMergeBatchId);
    expect(tasks[0].autoMergeBatchId).toBe(last.autoMergeBatchId);
  });

  it('accepts a refreshed token from the current authenticated request', async () => {
    const { api } = await import('./api');
    const authChanged = vi.fn();
    window.addEventListener('zy_auth_changed', authChanged);
    try {
      fetchMock.mockResolvedValue(profileResponse('alice-refreshed'));
      await api.getCurrentUser();
      expect(stored.get('zy_auth_token')).toBe('alice-refreshed');
      expect(authChanged).toHaveBeenCalledTimes(1);
    } finally {
      window.removeEventListener('zy_auth_changed', authChanged);
    }
  });

  it.each(['logout', 'switch account', 'newer refresh'])('ignores a delayed refresh after %s', async (action) => {
    const { api } = await import('./api');
    const pending = deferredResponse();
    fetchMock.mockReturnValue(pending.promise);
    const request = api.getCurrentUser();
    const expectedToken = action === 'logout' ? undefined : action === 'switch account' ? 'bob-token' : 'alice-newer';
    if (expectedToken) stored.set('zy_auth_token', expectedToken);
    else stored.delete('zy_auth_token');
    pending.resolve(profileResponse('alice-old-refresh'));
    await request;
    expect(stored.get('zy_auth_token')).toBe(expectedToken);
  });

  it('does not expire the new session when an old request returns 401', async () => {
    const { api } = await import('./api');
    const pending = deferredResponse();
    const unauthorized = vi.fn();
    window.addEventListener('zy_auth_unauthorized', unauthorized);
    try {
      fetchMock.mockReturnValue(pending.promise);
      const request = api.getCurrentUser();
      stored.set('zy_auth_token', 'bob-token');
      pending.resolve(new Response(JSON.stringify({ code: 401 }), { status: 401 }));
      await expect(request).rejects.toMatchObject({ status: 401 });
      expect(unauthorized).not.toHaveBeenCalled();
    } finally {
      window.removeEventListener('zy_auth_unauthorized', unauthorized);
    }
  });

  it('announces an explicit rejection of the current session', async () => {
    const { api } = await import('./api');
    const unauthorized = vi.fn();
    window.addEventListener('zy_auth_unauthorized', unauthorized);
    try {
      fetchMock.mockResolvedValue(new Response(JSON.stringify({ code: 401 }), { status: 401 }));
      await expect(api.getCurrentUser()).rejects.toMatchObject({ status: 401 });
      expect(unauthorized).toHaveBeenCalledTimes(1);
    } finally {
      window.removeEventListener('zy_auth_unauthorized', unauthorized);
    }
  });
});
