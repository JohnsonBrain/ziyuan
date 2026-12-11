import type { DownloadEvent } from '../types';

export interface SSEOptions {
  baseUrl: string;
  getAuthHeaders: () => Record<string, string>;
  checkAuthError: (res: Response, json: { code?: number; message?: string }) => void;
}

export const SSE_RECONNECT_BASE_MS = 2000;
export const SSE_RECONNECT_MAX_MS = 60000;

/**
 * Exponential backoff with jitter for reconnect delays. Without it, every tab retries
 * on a fixed 3–5s cadence while the backend restarts, multiplying load at the worst time.
 */
export function sseReconnectDelayMs(attempt: number, random: () => number = Math.random): number {
  const exp = Math.min(Math.max(attempt, 0), 5);
  const base = Math.min(SSE_RECONNECT_MAX_MS, SSE_RECONNECT_BASE_MS * 2 ** exp);
  const jitter = base * 0.2 * random();
  return Math.round(base + jitter);
}

export class SSEClientManager {
  private readonly baseUrl: string;
  private readonly getAuthHeaders: SSEOptions['getAuthHeaders'];
  private readonly checkAuthError: SSEOptions['checkAuthError'];

  private eventSource: EventSource | null = null;
  private listeners: Set<(event: DownloadEvent) => void> = new Set();
  private currentToken: string | null = null;
  private lastProbeTime = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private reconnectAttempts = 0;
  private connecting = false;
  // Tracks whether this manager has ever successfully connected. On every subsequent
  // (re)open we notify the app so it can re-fetch task state missed while offline.
  private hasOpenedOnce = false;

  constructor(opts: SSEOptions) {
    this.baseUrl = opts.baseUrl;
    this.getAuthHeaders = opts.getAuthHeaders;
    this.checkAuthError = opts.checkAuthError;
  }

  public subscribe(listener: (event: DownloadEvent) => void): () => void {
    this.listeners.add(listener);
    const token = localStorage.getItem('zy_auth_token') || '';
    if (token) {
      void this.ensureConnection();
    }

    return () => {
      this.listeners.delete(listener);
      if (this.listeners.size === 0) {
        this.closeConnection();
      }
    };
  }

  public refreshTokenConnection(): void {
    const token = localStorage.getItem('zy_auth_token') || '';
    if (token !== this.currentToken) {
      this.closeConnection();
      if (token && this.listeners.size > 0) {
        void this.ensureConnection();
      }
    }
  }

  private scheduleReconnect(): void {
    if (this.reconnectTimer || this.eventSource || this.connecting) return;
    if (this.listeners.size === 0) return;
    if (!localStorage.getItem('zy_auth_token')) return;
    const delay = sseReconnectDelayMs(this.reconnectAttempts);
    this.reconnectAttempts += 1;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      void this.ensureConnection();
    }, delay);
  }

  /** Called when the browser regains network: skip the pending backoff and retry now. */
  public handleOnline(): void {
    this.reconnectAttempts = 0;
    if (this.eventSource || this.connecting) return;
    if (this.listeners.size === 0) return;
    if (!localStorage.getItem('zy_auth_token')) return;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    void this.ensureConnection();
  }

  // EventSource cannot set an Authorization header, so each connection first mints a
  // single-use ticket and only the ticket travels in the URL.
  private async ensureConnection(): Promise<void> {
    if (this.eventSource || this.connecting) return;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }

    const token = localStorage.getItem('zy_auth_token') || '';
    if (!token) {
      return;
    }

    this.connecting = true;
    let ticket: string | null = null;
    try {
      const res = await fetch(`${this.baseUrl}/download/events-ticket`, {
        method: 'POST',
        headers: this.getAuthHeaders(),
      });
      const json = await res.json().catch(() => ({}));
      if (res.ok && json.code === 200 && json.data && json.data.ticket) {
        ticket = json.data.ticket as string;
      } else if (res.status === 401) {
        this.checkAuthError(res, json);
      }
    } catch (_) {
      ticket = null;
    } finally {
      this.connecting = false;
    }

    if (this.listeners.size === 0) return;
    if (localStorage.getItem('zy_auth_token') !== token) {
      this.closeConnection();
      void this.ensureConnection();
      return;
    }
    if (!ticket) {
      this.scheduleReconnect();
      return;
    }

    this.currentToken = token;
    const url = `${this.baseUrl}/download/events?ticket=${encodeURIComponent(ticket)}`;

    try {
      this.eventSource = new EventSource(url);

      this.eventSource.onopen = () => {
        this.reconnectAttempts = 0;
        if (this.hasOpenedOnce && typeof window !== 'undefined') {
          window.dispatchEvent(new CustomEvent('zy_sse_reconnected'));
        }
        this.hasOpenedOnce = true;
      };

      this.eventSource.addEventListener('download_progress', (e: MessageEvent) => {
        try {
          const data: DownloadEvent = JSON.parse(e.data);
          this.listeners.forEach((listener) => {
            try {
              listener(data);
            } catch (err) {
              console.error('SSE listener callback error:', err);
            }
          });
        } catch (err) {
          console.error('Failed to parse download event:', err);
        }
      });

      this.eventSource.onerror = () => {
        const now = Date.now();
        if (now - this.lastProbeTime > 5000) {
          this.lastProbeTime = now;
          const curToken = localStorage.getItem('zy_auth_token');
          if (curToken) {
            fetch(`${this.baseUrl}/auth/me`, { headers: this.getAuthHeaders() })
              .then(async (res) => {
                if (res.status === 401) {
                  const json = await res.json().catch(() => ({}));
                  this.checkAuthError(res, json);
                  this.closeConnection();
                }
              })
              .catch(() => {});
          }
        }

        if (this.eventSource && this.eventSource.readyState === EventSource.CLOSED) {
          this.closeConnection();
          this.scheduleReconnect();
        }
      };
    } catch (err) {
      console.warn('Failed to initialize EventSource:', err);
      this.eventSource = null;
      this.currentToken = null;
      this.scheduleReconnect();
    }
  }

  private closeConnection(): void {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.eventSource) {
      this.eventSource.close();
      this.eventSource = null;
      this.currentToken = null;
    }
  }
}

/** Create the shared SSE manager and wire global auth-change listeners. */
export function createSSEManager(opts: SSEOptions): SSEClientManager {
  const manager = new SSEClientManager(opts);
  if (typeof window !== 'undefined') {
    window.addEventListener('storage', (e) => {
      if (e.key === 'zy_auth_token') {
        manager.refreshTokenConnection();
      }
    });
    window.addEventListener('zy_auth_changed', () => {
      manager.refreshTokenConnection();
    });
    window.addEventListener('online', () => {
      manager.handleOnline();
    });
  }
  return manager;
}
