import type { DownloadEvent } from '../types';

export interface SSEOptions {
  baseUrl: string;
  getAuthHeaders: () => Record<string, string>;
  checkAuthError: (res: Response, json: { code?: number; message?: string }) => void;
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

  private scheduleReconnect(delayMs: number): void {
    if (this.reconnectTimer || this.eventSource || this.connecting) return;
    if (this.listeners.size === 0) return;
    if (!localStorage.getItem('zy_auth_token')) return;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      void this.ensureConnection();
    }, delayMs);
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
      this.scheduleReconnect(5000);
      return;
    }

    this.currentToken = token;
    const url = `${this.baseUrl}/download/events?ticket=${encodeURIComponent(ticket)}`;

    try {
      this.eventSource = new EventSource(url);

      this.eventSource.onopen = () => {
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
          this.scheduleReconnect(3000);
        }
      };
    } catch (err) {
      console.warn('Failed to initialize EventSource:', err);
      this.eventSource = null;
      this.currentToken = null;
      this.scheduleReconnect(5000);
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
  }
  return manager;
}
