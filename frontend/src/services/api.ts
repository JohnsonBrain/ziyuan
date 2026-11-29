import {
  Source,
  AggregatedVideo,
  VideoDetail,
  Episode,
  DownloadTask,
  DownloadEvent,
  Settings,
  SystemInfo,
  User,
  AuthResponse,
  AdminStats,
  UserRole,
  TempStats,
  VacuumResult,
  WatchHistory,
  DiskSpaceInfo,
  SystemHealthReport,
} from '../types';

const BASE_URL = '/api';

export const getAuthHeaders = (): Record<string, string> => {
  const token = localStorage.getItem('zy_auth_token');
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
  };
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }
  return headers;
};

// Remembers which session token a response was produced for. A 401 that arrives after
// the fetch interceptor already stored a refreshed token says nothing about the current
// session; treating it as an expiry popped the login modal for users who were still
// logged in.
const responseTokens = new WeakMap<Response, string | null>();

const checkAuthError = (res: Response, json: any) => {
  if (res.status === 401 || (json && json.code === 401)) {
    // Only dispatch zy_auth_unauthorized if the user actually had a stored token that was rejected,
    // avoiding popping up expired login modal on unauthenticated guest visits.
    const token = typeof window !== 'undefined' ? localStorage.getItem('zy_auth_token') : null;
    if (token) {
      const sentToken = responseTokens.get(res);
      if (sentToken !== undefined && sentToken !== token) {
        return;
      }
      window.dispatchEvent(
        new CustomEvent('zy_auth_unauthorized', {
          detail: { message: json?.message || '登录已失效，请重新登录' },
        })
      );
    }
  }
};

// Intercept global fetch responses to seamlessly refresh JWT tokens on sliding window expiration
if (typeof window !== 'undefined') {
  const originalFetch = window.fetch;
  window.fetch = async (...args) => {
    const sentToken = localStorage.getItem('zy_auth_token');
    const res = await originalFetch(...args);
    try {
      responseTokens.set(res, sentToken);
      const refreshedToken = res.headers.get('x-refresh-token') || res.headers.get('X-Refresh-Token');
      if (refreshedToken) {
        const curToken = localStorage.getItem('zy_auth_token');
        if (refreshedToken !== curToken) {
          localStorage.setItem('zy_auth_token', refreshedToken);
          window.dispatchEvent(new CustomEvent('zy_auth_changed'));
        }
      }
    } catch (_) {}
    return res;
  };
}

class SSEClientManager {
  private eventSource: EventSource | null = null;
  private listeners: Set<(event: DownloadEvent) => void> = new Set();
  private currentToken: string | null = null;
  private lastProbeTime = 0;
  private reconnectTimer: any = null;
  private connecting = false;
  // Tracks whether this manager has ever successfully connected. On every subsequent
  // (re)open we notify the app so it can re-fetch task state missed while offline.
  private hasOpenedOnce = false;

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
  // single-use ticket and only the ticket travels in the URL. The 12h session JWT used
  // to sit in that query string, where nginx/CDN access logs recorded it verbatim.
  private async ensureConnection(): Promise<void> {
    if (this.eventSource || this.connecting) return;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }

    const token = localStorage.getItem('zy_auth_token') || '';
    if (!token) {
      // SSE requires authentication; do not connect without valid token
      return;
    }

    this.connecting = true;
    let ticket: string | null = null;
    try {
      const res = await fetch(`${BASE_URL}/download/events-ticket`, {
        method: 'POST',
        headers: getAuthHeaders(),
      });
      const json = await res.json().catch(() => ({}));
      if (res.ok && json.code === 200 && json.data && json.data.ticket) {
        ticket = json.data.ticket as string;
      } else if (res.status === 401) {
        checkAuthError(res, json);
      }
    } catch (_) {
      ticket = null;
    } finally {
      this.connecting = false;
    }

    if (this.listeners.size === 0) return;
    if (localStorage.getItem('zy_auth_token') !== token) {
      // The session changed while the ticket was in flight; reconnect with the new one.
      this.closeConnection();
      void this.ensureConnection();
      return;
    }
    if (!ticket) {
      this.scheduleReconnect(5000);
      return;
    }

    this.currentToken = token;
    const url = `${BASE_URL}/download/events?ticket=${encodeURIComponent(ticket)}`;

    try {
      this.eventSource = new EventSource(url);

      this.eventSource.onopen = () => {
        if (this.hasOpenedOnce && typeof window !== 'undefined') {
          // Events may have been missed while the connection was down; ask pages to resync.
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
        // If disconnected or closed, probe /api/auth/me to check for token invalidation / user ban
        if (now - this.lastProbeTime > 5000) {
          this.lastProbeTime = now;
          const curToken = localStorage.getItem('zy_auth_token');
          if (curToken) {
            fetch(`${BASE_URL}/auth/me`, { headers: getAuthHeaders() })
              .then(async (res) => {
                if (res.status === 401) {
                  const json = await res.json().catch(() => ({}));
                  checkAuthError(res, json);
                  this.closeConnection();
                }
              })
              .catch(() => {});
          }
        }

        // If the browser gave up reconnecting (readyState === CLOSED) - which is also what
        // happens when the one-shot ticket was already consumed by its own retry attempt -
        // drop the stream and reconnect with a freshly minted ticket.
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

const sseManager = new SSEClientManager();

if (typeof window !== 'undefined') {
  window.addEventListener('storage', (e) => {
    if (e.key === 'zy_auth_token') {
      sseManager.refreshTokenConnection();
    }
  });
  window.addEventListener('zy_auth_changed', () => {
    sseManager.refreshTokenConnection();
  });
}

export const api = {
  // Sources (Admin Only)
  async getSources(onlyEnabled = false): Promise<Source[]> {
    const res = await fetch(`${BASE_URL}/sources?only_enabled=${onlyEnabled}`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取采集源失败 (${res.status})`);
    }
    return json.data || [];
  },

  async toggleSource(id: string, enabled: boolean): Promise<void> {
    const res = await fetch(`${BASE_URL}/sources/${id}/toggle`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ enabled }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `操作失败 (${res.status})`);
    }
  },

  async batchToggleSources(ids: string[], enabled: boolean): Promise<void> {
    const res = await fetch(`${BASE_URL}/sources/batch-toggle`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ ids, enabled }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `批量操作失败 (${res.status})`);
    }
  },

  async testSources(): Promise<Record<string, number>> {
    const res = await fetch(`${BASE_URL}/sources/test`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `测速失败 (${res.status})`);
    }
    return json.data || {};
  },

  async testSource(id: string): Promise<{ id: string; latencyMs: number; totalResources: number }> {
    const res = await fetch(`${BASE_URL}/sources/${encodeURIComponent(id)}/test`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `单站测速失败 (${res.status})`);
    }
    return json.data;
  },

  async addSource(src: Partial<Source>): Promise<Source> {
    const res = await fetch(`${BASE_URL}/sources`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify(src),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `添加采集源失败 (${res.status})`);
    }
    return json.data;
  },

  async exportSources(): Promise<Source[]> {
    const res = await fetch(`${BASE_URL}/sources/export`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `导出采集源失败 (${res.status})`);
    }
    return json.data || [];
  },

  async importSources(sources: Source[]): Promise<{ imported: number; total: number }> {
    const res = await fetch(`${BASE_URL}/sources/import`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify(sources),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `导入采集源失败 (${res.status})`);
    }
    return json.data;
  },

  async deleteSource(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/sources/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `删除采集源失败 (${res.status})`);
    }
  },

  async batchDeleteSources(ids: string[]): Promise<{ count: number }> {
    const res = await fetch(`${BASE_URL}/sources/batch-delete`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ ids }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `批量删除采集源失败 (${res.status})`);
    }
    return json.data;
  },

  async disableOfflineSources(): Promise<{ disabledCount: number }> {
    const res = await fetch(`${BASE_URL}/sources/disable-offline`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `停用离线源失败 (${res.status})`);
    }
    return json.data;
  },

  // Search & Detail
  async searchVideos(
    keyword: string,
    page = 1,
    sourceIds: string[] = [],
    signal?: AbortSignal
  ): Promise<{ total: number; results: AggregatedVideo[] }> {
    const params = new URLSearchParams({
      wd: keyword,
      page: String(page),
    });
    if (sourceIds.length > 0) {
      params.set('sources', sourceIds.join(','));
    }
    const res = await fetch(`${BASE_URL}/search?${params.toString()}`, { signal });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `搜索请求失败 (${res.status})`);
    }
    return json.data || { total: 0, results: [] };
  },

  async searchVideosStream(
    keyword: string,
    options: {
      page?: number;
      sourceIds?: string[];
      signal?: AbortSignal;
      onBatch: (event: { source: string; finishedSources: number; totalSources: number; items: AggregatedVideo[] }) => void;
      onDone?: (data: { total: number; keyword: string }) => void;
      onError?: (err: Error) => void;
    }
  ): Promise<void> {
    const params = new URLSearchParams({
      wd: keyword,
      page: String(options.page || 1),
    });
    if (options.sourceIds && options.sourceIds.length > 0) {
      params.set('sources', options.sourceIds.join(','));
    }

    const res = await fetch(`${BASE_URL}/search/stream?${params.toString()}`, {
      headers: {
        Accept: 'text/event-stream',
      },
      signal: options.signal,
    });

    if (!res.ok) {
      // Surface the backend message (e.g. rate limiting) instead of a bare status code.
      let message = `搜索请求失败 (${res.status})`;
      try {
        const errorBody = await res.json();
        if (errorBody && typeof errorBody.message === 'string' && errorBody.message) {
          message = errorBody.message;
        }
      } catch (_) {
        // Not a JSON error body, keep the status-based message.
      }
      if (res.status === 401) checkAuthError(res, { code: 401 });
      throw new Error(message);
    }

    if (!res.body) {
      throw new Error('ReadableStream not supported by this browser');
    }

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';

    const parseBlock = (block: string) => {
      if (!block.trim()) return;
      let eventType = 'message';
      let eventData = '';

      for (const line of block.split('\n')) {
        if (line.startsWith('event:')) {
          eventType = line.slice(6).trim();
        } else if (line.startsWith('data:')) {
          eventData = line.slice(5).trim();
        }
      }

      if (eventType === 'batch' && eventData) {
        try {
          const parsed = JSON.parse(eventData);
          options.onBatch(parsed);
        } catch (_) {}
      } else if (eventType === 'done' && eventData) {
        try {
          const parsed = JSON.parse(eventData);
          if (options.onDone) options.onDone(parsed);
        } catch (_) {}
      } else if (eventType === 'error' && eventData) {
        try {
          const parsed = JSON.parse(eventData);
          if (options.onError) options.onError(new Error(parsed.error || 'Search error'));
        } catch (_) {}
      }
    };

    while (true) {
      const { done, value } = await reader.read();
      if (done) break;

      buffer += decoder.decode(value, { stream: true });
      const blocks = buffer.split('\n\n');
      buffer = blocks.pop() || '';

      for (const block of blocks) {
        parseBlock(block);
      }
    }

    if (buffer.trim()) {
      parseBlock(buffer);
    }
  },

  async getVideoDetail(sourceId: string, vodId: string | number): Promise<VideoDetail> {
    const res = await fetch(`${BASE_URL}/detail?source_id=${encodeURIComponent(sourceId)}&vod_id=${encodeURIComponent(vodId)}`);
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取资源详情失败 (${res.status})`);
    }
    return json.data;
  },

  // Downloads
  // Media access tokens are what <video>/hls.js use: the browser cannot attach an
  // Authorization header to media requests, so /downloads URLs carry this short-lived,
  // media-only token instead of the long-lived session JWT.
  async getMediaToken(): Promise<{ token: string; expiresAt: number; expiresIn: number }> {
    const res = await fetch(`${BASE_URL}/download/media-token`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取媒体访问凭据失败 (${res.status})`);
    }
    return json.data;
  },

  async createDownloadTasks(title: string, sourceName: string, episodes: Episode[], autoMerge?: boolean): Promise<DownloadTask[]> {
    // When episode count exceeds backend single-batch limit (150),
    // automatically chunk requests in batches of 150 to prevent HTTP 400 errors.
    // When autoMerge is true, propagate a shared autoMergeBatchId across all chunks.
    if (episodes.length > 150) {
      const chunkSize = 150;
      const allResults: DownloadTask[] = [];
      const sharedBatchId = autoMerge && episodes.length >= 2 
        ? `amb_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}` 
        : undefined;

      for (let i = 0; i < episodes.length; i += chunkSize) {
        const chunk = episodes.slice(i, i + chunkSize);
        const res = await fetch(`${BASE_URL}/download/tasks`, {
          method: 'POST',
          headers: getAuthHeaders(),
          body: JSON.stringify({
            title,
            sourceName,
            episodes: chunk,
            autoMerge: Boolean(autoMerge),
            autoMergeBatchId: sharedBatchId,
          }),
        });
        const json = await res.json().catch(() => ({}));
        if (!res.ok || json.code !== 200) {
          checkAuthError(res, json);
          throw new Error(json.message || `创建下载任务失败 (${res.status})`);
        }
        if (Array.isArray(json.data)) {
          allResults.push(...json.data);
        }
      }
      return allResults;
    }

    const res = await fetch(`${BASE_URL}/download/tasks`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ title, sourceName, episodes, autoMerge: Boolean(autoMerge) }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `创建下载任务失败 (${res.status})`);
    }
    return json.data || [];
  },

  async getDownloadTasks(userId?: string): Promise<DownloadTask[]> {
    const url = userId ? `${BASE_URL}/download/tasks?user_id=${encodeURIComponent(userId)}` : `${BASE_URL}/download/tasks`;
    const res = await fetch(url, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取任务列表失败 (${res.status})`);
    }
    return Array.isArray(json.data) ? json.data : (json.data?.tasks || []);
  },

  async getDownloadTask(id: string): Promise<DownloadTask> {
    const res = await fetch(`${BASE_URL}/download/tasks/${encodeURIComponent(id)}`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取任务详情失败 (${res.status})`);
    }
    return json.data;
  },

  async getDownloadTasksPaged(options: {
    page?: number;
    limit?: number;
    status?: string;
    userId?: string;
    kw?: string;
  } = {}): Promise<{
    tasks: DownloadTask[];
    total: number;
    page: number;
    limit: number;
    counts?: {
      all: number;
      downloading: number;
      completed: number;
      failed: number;
      other: number;
    };
  }> {
    const params = new URLSearchParams();
    if (options.page) params.set('page', String(options.page));
    if (options.limit) params.set('limit', String(options.limit));
    if (options.status) params.set('status', options.status);
    if (options.userId) params.set('user_id', options.userId);
    if (options.kw) params.set('kw', options.kw);

    const res = await fetch(`${BASE_URL}/download/tasks?${params.toString()}`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取分页任务列表失败 (${res.status})`);
    }
    return json.data || { tasks: [], total: 0, page: 1, limit: 20 };
  },

  async getDiskSpace(): Promise<{
    diskSpace: DiskSpaceInfo;
    minFreeDiskGB?: number;
    downloadDir?: string;
    maxDownloadSpeedMB?: number;
  }> {
    const res = await fetch(`${BASE_URL}/download/disk-space`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '获取磁盘空间信息失败');
    }
    return json.data;
  },

  async batchActionTasks(
    action: 'pause' | 'resume' | 'retry' | 'delete',
    taskIds?: string[],
    deleteFile = false
  ): Promise<{ action: string; affected: number }> {
    const res = await fetch(`${BASE_URL}/download/tasks/batch-action`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({
        action,
        taskIds: taskIds && taskIds.length > 0 ? taskIds : undefined,
        deleteFile,
      }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `批量操作失败 (${res.status})`);
    }
    return json.data;
  },

  async pauseTask(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/download/tasks/${id}/pause`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `暂停任务失败 (${res.status})`);
    }
  },

  async resumeTask(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/download/tasks/${id}/resume`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `恢复任务失败 (${res.status})`);
    }
  },

  async retryTask(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/download/tasks/${id}/retry`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `重试任务失败 (${res.status})`);
    }
  },

  async topTask(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/download/tasks/${id}/top`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `置顶任务失败 (${res.status})`);
    }
  },

  async switchTaskSource(id: string, sourceName: string, sourceUrl: string): Promise<DownloadTask> {
    const res = await fetch(`${BASE_URL}/download/tasks/${id}/switch-source`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ sourceName, sourceUrl }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `切换采集源失败 (${res.status})`);
    }
    return json.data;
  },

  async deleteTask(id: string, deleteFile = false): Promise<void> {
    const res = await fetch(`${BASE_URL}/download/tasks/${id}?delete_file=${deleteFile}`, {
      method: 'DELETE',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `删除任务失败 (${res.status})`);
    }
  },

  async mergeEpisodes(title: string, taskIds: string[], outputName?: string): Promise<DownloadTask> {
    const res = await fetch(`${BASE_URL}/download/merge-episodes`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ title, taskIds, outputName }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `合并剧集失败 (${res.status})`);
    }
    return json.data;
  },

  async openTaskFolder(taskId: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/download/open-folder`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ taskId }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '打开文件位置失败');
    }
  },

  // SSE Subscription with singleton connection and authentication
  subscribeDownloadEvents(onEvent: (event: DownloadEvent) => void): () => void {
    return sseManager.subscribe(onEvent);
  },

  refreshSSEConnection(): void {
    sseManager.refreshTokenConnection();
  },

  // Settings (Admin Only)
  async getSettings(): Promise<Settings> {
    const res = await fetch(`${BASE_URL}/settings`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取系统设置失败 (${res.status})`);
    }
    return json.data;
  },

  async updateSettings(settings: Settings): Promise<void> {
    const res = await fetch(`${BASE_URL}/settings`, {
      method: 'PUT',
      headers: getAuthHeaders(),
      body: JSON.stringify(settings),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `更新系统设置失败 (${res.status})`);
    }
  },

  async testFFmpeg(ffmpegPath: string): Promise<{ valid: boolean; version?: string; resolvedPath?: string }> {
    const res = await fetch(`${BASE_URL}/settings/test-ffmpeg`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ ffmpegPath }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `测试 FFmpeg 失败 (${res.status})`);
    }
    return json.data || { valid: true };
  },

  async testDirectory(directory: string): Promise<{
    valid: boolean;
    path: string;
    absPath?: string;
    availableFormat?: string;
    message?: string;
  }> {
    const res = await fetch(`${BASE_URL}/settings/test-dir`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ directory }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `测试目录权限失败 (${res.status})`);
    }
    return json.data || { valid: true, path: directory };
  },

  async getSystemInfo(): Promise<SystemInfo> {
    const res = await fetch(`${BASE_URL}/system/info`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取运行环境信息失败 (${res.status})`);
    }
    return json.data;
  },

  async getTempStats(): Promise<TempStats> {
    const res = await fetch(`${BASE_URL}/system/temp-stats`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取临时分片统计失败 (${res.status})`);
    }
    return json.data;
  },

  async cleanTemp(cleanAll = false): Promise<{
    cleanedFolders: number;
    cleanedBytes: number;
    cleanedFormat: string;
    freedBytes?: number;
    freedFormat?: string;
  }> {
    const res = await fetch(`${BASE_URL}/system/clean-temp`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ cleanAll }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `清理临时分片缓存失败 (${res.status})`);
    }
    const data = json.data || {};
    return {
      cleanedFolders: data.cleanedFolders || 0,
      cleanedBytes: data.cleanedBytes ?? data.freedBytes ?? 0,
      cleanedFormat: data.cleanedFormat || data.freedFormat || '0 B',
      freedBytes: data.freedBytes ?? data.cleanedBytes ?? 0,
      freedFormat: data.freedFormat || data.cleanedFormat || '0 B',
    };
  },

  async vacuumDatabase(): Promise<VacuumResult> {
    const res = await fetch(`${BASE_URL}/system/vacuum`, {
      method: 'POST',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `数据库整理压缩失败 (${res.status})`);
    }
    return json.data;
  },

  // Auth
  async getCaptcha(): Promise<{ captchaId: string; captchaSvg: string }> {
    const res = await fetch(`${BASE_URL}/auth/captcha`);
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      throw new Error(json.message || '获取验证码失败');
    }
    return json.data;
  },

  async register(username: string, password: string): Promise<AuthResponse> {
    const res = await fetch(`${BASE_URL}/auth/register`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      throw new Error(json.message || `注册失败 (${res.status})`);
    }
    return json.data;
  },

  async login(username: string, password: string, captchaId = '', captchaCode = ''): Promise<AuthResponse> {
    const res = await fetch(`${BASE_URL}/auth/login`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password, captchaId, captchaCode }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      throw new Error(json.message || `登录失败 (${res.status})`);
    }
    return json.data;
  },

  async getCurrentUser(): Promise<User> {
    const res = await fetch(`${BASE_URL}/auth/me`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      const err: any = new Error(json.message || `获取用户信息失败 (${res.status})`);
      err.status = res.status;
      throw err;
    }
    return json.data;
  },

  async changePassword(oldPassword: string, newPassword: string): Promise<{ token?: string }> {
    const res = await fetch(`${BASE_URL}/auth/password`, {
      method: 'PUT',
      headers: getAuthHeaders(),
      body: JSON.stringify({ oldPassword, newPassword }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '修改密码失败');
    }
    return json.data || {};
  },

  // Admin Management
  async getAdminStats(): Promise<AdminStats> {
    const res = await fetch(`${BASE_URL}/admin/stats`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '获取统计信息失败');
    }
    return json.data;
  },

  async getSystemHealth(): Promise<SystemHealthReport> {
    const res = await fetch(`${BASE_URL}/admin/health`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '获取系统健康体检报告失败');
    }
    return json.data;
  },

  async getAdminUsers(): Promise<User[]> {
    const res = await fetch(`${BASE_URL}/admin/users`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '获取用户列表失败');
    }
    return json.data || [];
  },

  async createAdminUser(username: string, password: string, role: UserRole): Promise<User> {
    const res = await fetch(`${BASE_URL}/admin/users`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify({ username, password, role }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '添加用户失败');
    }
    return json.data;
  },

  async updateAdminUserStatus(id: string, status: number): Promise<void> {
    const res = await fetch(`${BASE_URL}/admin/users/${id}/status`, {
      method: 'PUT',
      headers: getAuthHeaders(),
      body: JSON.stringify({ status }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '更新用户状态失败');
    }
  },

  async updateAdminUserRole(id: string, role: UserRole): Promise<void> {
    const res = await fetch(`${BASE_URL}/admin/users/${id}/role`, {
      method: 'PUT',
      headers: getAuthHeaders(),
      body: JSON.stringify({ role }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '更新用户角色失败');
    }
  },

  async resetAdminUserPassword(id: string, newPassword: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/admin/users/${id}/reset-password`, {
      method: 'PUT',
      headers: getAuthHeaders(),
      body: JSON.stringify({ newPassword }),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '重置密码失败');
    }
  },

  async deleteAdminUser(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/admin/users/${id}`, {
      method: 'DELETE',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '删除用户失败');
    }
  },

  async backupDatabase(): Promise<Blob> {
    const token = localStorage.getItem('zy_auth_token');
    const headers: Record<string, string> = {};
    if (token) {
      headers['Authorization'] = `Bearer ${token}`;
    }
    const res = await fetch(`${BASE_URL}/admin/backup`, {
      headers,
    });
    if (!res.ok) {
      const json = await res.json().catch(() => ({}));
      checkAuthError(res, json);
      throw new Error(json.message || '备份数据库失败');
    }
    return await res.blob();
  },

  // Watch History
  async getWatchHistory(limit = 50): Promise<WatchHistory[]> {
    const res = await fetch(`${BASE_URL}/history?limit=${limit}`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '获取观看历史失败');
    }
    return json.data || [];
  },

  async getVideoWatchHistory(title: string): Promise<WatchHistory[]> {
    const res = await fetch(`${BASE_URL}/history/item?title=${encodeURIComponent(title)}`, {
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '获取剧集播放进度失败');
    }
    return json.data || [];
  },

  async saveWatchHistory(item: {
    videoTitle: string;
    episodeName: string;
    sourceName: string;
    progressSeconds: number;
    durationSeconds: number;
    poster?: string;
  }): Promise<WatchHistory> {
    const res = await fetch(`${BASE_URL}/history`, {
      method: 'POST',
      headers: getAuthHeaders(),
      body: JSON.stringify(item),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '保存播放进度失败');
    }
    return json.data;
  },

  async deleteWatchHistory(id: string): Promise<void> {
    const res = await fetch(`${BASE_URL}/history/${id}`, {
      method: 'DELETE',
      headers: getAuthHeaders(),
    });
    // 404 means the record (or its whole title group) is already gone, which is the
    // outcome the caller wanted; treating it as a failure only surfaced a spurious toast.
    if (res.status === 404) return;
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '删除历史记录失败');
    }
  },

  async clearWatchHistory(): Promise<void> {
    const res = await fetch(`${BASE_URL}/history`, {
      method: 'DELETE',
      headers: getAuthHeaders(),
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || '清空历史记录失败');
    }
  },
};
