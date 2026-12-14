// Keep authentication handling scoped to application requests. In particular, a
// delayed refresh must never resurrect a logged-out session or replace a new login.
const responseTokens = new WeakMap<Response, string | null>();

export async function authFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
  const authorization = headers.get('Authorization');
  const sentToken = authorization?.match(/^Bearer\s+(.+)$/i)?.[1] ?? null;
  const response = await fetch(input, init);
  responseTokens.set(response, sentToken);

  const refreshedToken = response.headers.get('x-refresh-token');
  if (response.ok && sentToken && refreshedToken && refreshedToken !== sentToken &&
      localStorage.getItem('zy_auth_token') === sentToken) {
    localStorage.setItem('zy_auth_token', refreshedToken);
    window.dispatchEvent(new CustomEvent('zy_auth_changed'));
  }
  return response;
}

export function checkAuthError(response: Response, json: { code?: number; message?: string }): void {
  if (response.status !== 401 && json.code !== 401) return;
  const token = localStorage.getItem('zy_auth_token');
  // Only the session actually sent in this request can be rejected by its response.
  if (token && responseTokens.get(response) === token) {
    window.dispatchEvent(new CustomEvent('zy_auth_unauthorized', {
      detail: { message: json.message || '登录已失效，请重新登录' },
    }));
  }
}
