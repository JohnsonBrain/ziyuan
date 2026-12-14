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

  it('keeps the browser fetch implementation unchanged', async () => {
    await import('./api');
    expect(window.fetch).toBe(fetchMock);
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
