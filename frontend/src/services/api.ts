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
  AdminUserPage,
  UserRole,
  TempStats,
  VacuumResult,
  WatchHistory,
  DiskSpaceInfo,
  SystemHealthReport,
} from '../types';

import { countUsersByRole, filterUsers, type UserRoleFilter } from '../utils/userList';
import type { SortByField, SortOrder, TaskCounts } from '../utils/taskFilters';
import { clampPage, pageCount, paginateSlice } from '../utils/pagination';
import { createSSEManager } from './sseClient';
import { authFetch, checkAuthError } from './authTransport';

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

const sseManager = createSSEManager({ baseUrl: BASE_URL, getAuthHeaders, checkAuthError, fetch: authFetch });

// Unified JSON request helper: attaches auth headers, parses the envelope and
// normalizes 401 handling, so individual endpoints only describe their payload.
async function request<T>(path: string, init: RequestInit = {}, fallbackError = '请求失败'): Promise<T> {
  const res = await authFetch(`${BASE_URL}${path}`, {
    ...init,
    headers: { ...getAuthHeaders(), ...(init.headers as Record<string, string> | undefined) },
  });
  const json = await res.json().catch(() => ({}));
  if (!res.ok || json.code !== 200) {
    checkAuthError(res, json);
    const error = new Error(json.message || `${fallbackError} (${res.status})`) as Error & { status?: number };
    error.status = res.status;
    throw error;
  }
  return json.data as T;
}

export const api = {
  // Sources (Admin Only)
  async getSources(onlyEnabled = false): Promise<Source[]> {
    return (
      (await request<Source[]>(`/sources?only_enabled=${onlyEnabled}`, {}, '获取采集源失败')) || []
    );
  },

  async toggleSource(id: string, enabled: boolean): Promise<void> {
    await request<void>(`/sources/${id}/toggle`, { method: 'POST', body: JSON.stringify({ enabled }) }, '操作失败');
  },

  async batchToggleSources(ids: string[], enabled: boolean): Promise<void> {
    await request<void>(`/sources/batch-toggle`, { method: 'POST', body: JSON.stringify({ ids, enabled }) }, '批量操作失败');
  },

  async testSources(): Promise<Record<string, number>> {
    return (await request<Record<string, number>>(`/sources/test`, { method: 'POST' }, '测速失败')) || {};
  },

  async testSource(id: string): Promise<{ id: string; latencyMs: number; totalResources: number }> {
    return request(`/sources/${encodeURIComponent(id)}/test`, { method: 'POST' }, '单站测速失败');
  },

  async addSource(src: Partial<Source>): Promise<Source> {
    return request<Source>(`/sources`, { method: 'POST', body: JSON.stringify(src) }, '添加采集源失败');
  },

  async exportSources(): Promise<Source[]> {
    return (await request<Source[]>(`/sources/export`, {}, '导出采集源失败')) || [];
  },

  async importSources(sources: Source[]): Promise<{ imported: number; total: number }> {
    return request(`/sources/import`, { method: 'POST', body: JSON.stringify(sources) }, '导入采集源失败');
  },

  async deleteSource(id: string): Promise<void> {
    await request<void>(`/sources/${encodeURIComponent(id)}`, { method: 'DELETE' }, '删除采集源失败');
  },

  async batchDeleteSources(ids: string[]): Promise<{ count: number }> {
    return request(`/sources/batch-delete`, { method: 'POST', body: JSON.stringify({ ids }) }, '批量删除采集源失败');
  },

  async disableOfflineSources(): Promise<{ disabledCount: number }> {
    return request(`/sources/disable-offline`, { method: 'POST' }, '停用离线源失败');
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
    return (
      (await request<{ total: number; results: AggregatedVideo[] }>(`/search?${params.toString()}`, { signal }, '搜索请求失败')) || { total: 0, results: [] }
    );
  },

  async searchVideosStream(
    keyword: string,
    options: {
      page?: number;
      sourceIds?: string[];
      signal?: AbortSignal;
      onBatch: (event: { source: string; finishedSources: number; totalSources: number; items: AggregatedVideo[] }) => void;
      onDone?: (data: { total: number; keyword: string; orderedTitles?: string[] }) => void;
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

    const res = await authFetch(`${BASE_URL}/search/stream?${params.toString()}`, {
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
      const failure = new Error(message);
      // The same query would be rejected again by the non-streaming endpoint.
      if (options.onError && [400, 401, 403, 429].includes(res.status)) {
        options.onError(failure);
        return;
      }
      throw failure;
    }

    if (!res.body) {
      throw new Error('ReadableStream not supported by this browser');
    }

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    let finished = false;

    const parseBlock = (block: string) => {
      if (finished || !block.trim()) return;
      let eventType = 'message';
      const lines: string[] = [];

      for (const line of block.split(/\r?\n/)) {
        if (line.startsWith('event:')) {
          eventType = line.slice(6).trim();
        } else if (line.startsWith('data:')) {
          lines.push(line.slice(5).trimStart());
        }
      }

      if (!lines.length || !['batch', 'done', 'error'].includes(eventType)) return;
      const parsed = JSON.parse(lines.join('\n'));
      if (eventType === 'batch') {
        options.onBatch(parsed);
      } else if (eventType === 'done') {
        finished = true;
        options.onDone?.(parsed);
      } else {
        finished = true;
        const failure = new Error(parsed.error || '搜索失败');
        if (!options.onError) throw failure;
        options.onError(failure);
      }
    };

    try {
      while (!finished) {
        const { done, value } = await reader.read();
        buffer += decoder.decode(value, { stream: !done });
        const blocks = buffer.split(/\r?\n\r?\n/);
        buffer = blocks.pop() || '';
        for (const block of blocks) parseBlock(block);
        if (done) {
          parseBlock(buffer);
          if (!finished) throw new Error('搜索连接提前中断');
        }
      }
    } finally {
      await reader.cancel().catch(() => {});
      reader.releaseLock();
    }
  },

  async getVideoDetail(sourceId: string, vodId: string | number, signal?: AbortSignal): Promise<VideoDetail> {
    return request<VideoDetail>(`/detail?source_id=${encodeURIComponent(sourceId)}&vod_id=${encodeURIComponent(vodId)}`, { signal }, '获取资源详情失败');
  },

  // Downloads
  // Media access tokens are what <video>/hls.js use: the browser cannot attach an
  // Authorization header to media requests, so /downloads URLs carry this short-lived,
  // media-only token instead of the long-lived session JWT.
  async getMediaToken(): Promise<{ token: string; expiresAt: number; expiresIn: number }> {
    return request<{ token: string; expiresAt: number; expiresIn: number }>(`/download/media-token`, {}, '获取媒体访问凭据失败');
  },

  async createDownloadTasks(title: string, sourceName: string, episodes: Episode[], autoMerge?: boolean): Promise<DownloadTask[]> {
    const chunkSize = 150;
    if (!episodes.length) throw new Error('请至少选择一个分集');
    const sharedBatchId = autoMerge && episodes.length > chunkSize
      ? `amb_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`
      : undefined;
    const allResults: DownloadTask[] = [];
    const owner = localStorage.getItem('zy_auth_user');
    for (let offset = 0; offset < episodes.length; offset += chunkSize) {
      if (offset && localStorage.getItem('zy_auth_user') !== owner) {
        throw new Error('账号已切换，已停止提交后续分集');
      }
      const tasks = await request<DownloadTask[]>('/download/tasks', {
        method: 'POST',
        body: JSON.stringify({
          title, sourceName, episodes: episodes.slice(offset, offset + chunkSize),
          autoMerge: Boolean(autoMerge),
          autoMergeBatchId: sharedBatchId,
          moreEpisodes: sharedBatchId ? offset + chunkSize < episodes.length : undefined,
        }),
      }, '创建下载任务失败');
      if (!Array.isArray(tasks) || !tasks.length) throw new Error('未收到已创建的任务');
      allResults.push(...tasks);
    }
    if (sharedBatchId) {
      for (const task of allResults) task.autoMergeBatchId = sharedBatchId;
    }
    return allResults;
  },

  async getDownloadTasks(userId?: string, signal?: AbortSignal): Promise<DownloadTask[]> {
    const url = userId ? `${BASE_URL}/download/tasks?user_id=${encodeURIComponent(userId)}` : `${BASE_URL}/download/tasks`;
    const res = await authFetch(url, {
      headers: getAuthHeaders(), signal,
    });
    const json = await res.json().catch(() => ({}));
    if (!res.ok || json.code !== 200) {
      checkAuthError(res, json);
      throw new Error(json.message || `获取任务列表失败 (${res.status})`);
    }
    return Array.isArray(json.data) ? json.data : (json.data?.tasks || []);
  },

  async getCompletedPlaylist(title: string) {
    return request<Pick<DownloadTask, 'id' | 'episode' | 'relativePath'>[]>(
      `/download/playlist?title=${encodeURIComponent(title)}`, {}, '获取本地播放列表失败'
    );
  },

  async getDownloadTask(id: string): Promise<DownloadTask> {
    return request<DownloadTask>(`/download/tasks/${encodeURIComponent(id)}`, {}, '获取任务详情失败');
  },

  async getDownloadTasksPaged(options: {
    sortBy?: Exclude<SortByField, 'title'>;
    order?: SortOrder;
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
    counts?: TaskCounts;
  }> {
    const params = new URLSearchParams();
    if (options.page) params.set('page', String(options.page));
    if (options.limit) params.set('limit', String(options.limit));
    if (options.status) params.set('status', options.status);
    if (options.userId) params.set('user_id', options.userId);
    if (options.kw) params.set('kw', options.kw);
    if (options.sortBy) params.set('sortBy', options.sortBy);
    if (options.order) params.set('order', options.order);

    const res = await authFetch(`${BASE_URL}/download/tasks?${params.toString()}`, {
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
    return request<{
      diskSpace: DiskSpaceInfo;
      minFreeDiskGB?: number;
      downloadDir?: string;
      maxDownloadSpeedMB?: number;
    }>(`/download/disk-space`, {}, '获取磁盘空间信息失败');
  },

  async batchActionTasks(
    action: 'pause' | 'resume' | 'retry' | 'delete',
    taskIds?: string[],
    deleteFile = false
  ): Promise<{ action: string; affected: number }> {
    if ((taskIds !== undefined || action === 'delete') && !taskIds?.length) {
      throw new Error('请至少选择一个任务');
    }
    return request<{ action: string; affected: number }>(`/download/tasks/batch-action`, {
      method: 'POST',
      body: JSON.stringify({
        action,
        taskIds,
        deleteFile,
      }),
    }, '批量操作失败');
  },

  async pauseTask(id: string): Promise<void> {
    await request<void>(`/download/tasks/${id}/pause`, { method: 'POST' }, '暂停任务失败');
  },

  async resumeTask(id: string): Promise<void> {
    await request<void>(`/download/tasks/${id}/resume`, { method: 'POST' }, '恢复任务失败');
  },

  async retryTask(id: string): Promise<void> {
    await request<void>(`/download/tasks/${id}/retry`, { method: 'POST' }, '重试任务失败');
  },

  async topTask(id: string): Promise<void> {
    await request<void>(`/download/tasks/${id}/top`, { method: 'POST' }, '置顶任务失败');
  },

  async switchTaskSource(id: string, sourceName: string, sourceUrl: string): Promise<DownloadTask> {
    return request<DownloadTask>(`/download/tasks/${id}/switch-source`, { method: 'POST', body: JSON.stringify({ sourceName, sourceUrl }) }, '切换采集源失败');
  },

  async deleteTask(id: string, deleteFile = false): Promise<void> {
    await request<void>(`/download/tasks/${id}?delete_file=${deleteFile}`, { method: 'DELETE' }, '删除任务失败');
  },

  async mergeEpisodes(title: string, taskIds: string[], outputName?: string): Promise<DownloadTask> {
    return request<DownloadTask>(`/download/merge-episodes`, { method: 'POST', body: JSON.stringify({ title, taskIds, outputName }) }, '合并剧集失败');
  },

  async openTaskFolder(taskId: string): Promise<void> {
    await request<void>(`/download/open-folder`, { method: 'POST', body: JSON.stringify({ taskId }) }, '打开文件位置失败');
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
    return request<Settings>(`/settings`, {}, '获取系统设置失败');
  },

  async updateSettings(changes: Partial<Omit<Settings, 'jwtSecret'>>): Promise<Settings> {
    const applied = await request<Settings>('/settings', { method: 'PATCH', body: JSON.stringify(changes) }, '更新系统设置失败');
    if (!applied) throw new Error('未收到服务器保存后的配置，请刷新核对');
    return applied;
  },

  async testFFmpeg(ffmpegPath: string): Promise<{ valid: boolean; version?: string; resolvedPath?: string }> {
    return request('/settings/test-ffmpeg', { method: 'POST', body: JSON.stringify({ ffmpegPath }) }, '测试 FFmpeg 失败');
  },

  async testDirectory(directory: string): Promise<{
    valid: boolean;
    path: string;
    absPath?: string;
    availableFormat?: string;
    message?: string;
  }> {
    return request('/settings/test-dir', { method: 'POST', body: JSON.stringify({ directory }) }, '测试目录权限失败');
  },

  async getSystemInfo(): Promise<SystemInfo> {
    return request<SystemInfo>(`/system/info`, {}, '获取运行环境信息失败');
  },

  async getTempStats(): Promise<TempStats> {
    return request<TempStats>(`/system/temp-stats`, {}, '获取临时分片统计失败');
  },

  async cleanTemp(cleanAll = false): Promise<{
    cleanedFolders: number;
    cleanedBytes: number;
    cleanedFormat: string;
    freedBytes?: number;
    freedFormat?: string;
  }> {
    const data =
      (await request<{
        cleanedFolders?: number;
        cleanedBytes?: number;
        cleanedFormat?: string;
        freedBytes?: number;
        freedFormat?: string;
      }>(`/system/clean-temp`, { method: 'POST', body: JSON.stringify({ cleanAll }) }, '清理临时分片缓存失败')) || {};
    return {
      cleanedFolders: data.cleanedFolders || 0,
      cleanedBytes: data.cleanedBytes ?? data.freedBytes ?? 0,
      cleanedFormat: data.cleanedFormat || data.freedFormat || '0 B',
      freedBytes: data.freedBytes ?? data.cleanedBytes ?? 0,
      freedFormat: data.freedFormat || data.cleanedFormat || '0 B',
    };
  },

  async vacuumDatabase(): Promise<VacuumResult> {
    return request<VacuumResult>(`/system/vacuum`, { method: 'POST' }, '数据库整理压缩失败');
  },

  // Auth
  async getCaptcha(): Promise<{ captchaId: string; captchaSvg: string }> {
    return request(`/auth/captcha`, {}, '获取验证码失败');
  },

  async register(username: string, password: string): Promise<AuthResponse> {
    return request<AuthResponse>(`/auth/register`, { method: 'POST', body: JSON.stringify({ username, password }) }, '注册失败');
  },

  async login(username: string, password: string, captchaId = '', captchaCode = ''): Promise<AuthResponse> {
    return request<AuthResponse>(`/auth/login`, { method: 'POST', body: JSON.stringify({ username, password, captchaId, captchaCode }) }, '登录失败');
  },

  async getCurrentUser(): Promise<User> {
    return request<User>(`/auth/me`, {}, '获取用户信息失败');
  },

  async changePassword(oldPassword: string, newPassword: string): Promise<{ token?: string }> {
    return (
      (await request<{ token?: string }>(`/auth/password`, { method: 'PUT', body: JSON.stringify({ oldPassword, newPassword }) }, '修改密码失败')) || {}
    );
  },

  // Admin Management
  async getAdminStats(signal?: AbortSignal): Promise<AdminStats> {
    return request<AdminStats>(`/admin/stats`, { signal }, '获取统计信息失败');
  },

  async getSystemHealth(signal?: AbortSignal): Promise<SystemHealthReport> {
    return request<SystemHealthReport>(`/admin/health`, { signal }, '获取系统健康体检报告失败');
  },

  async getAdminUsers(page: number, pageSize: number, role: UserRoleFilter, query: string, signal?: AbortSignal): Promise<AdminUserPage> {
    const params = new URLSearchParams({ page: String(page), pageSize: String(pageSize), role, q: query.trim() });
    const data = await request<AdminUserPage | User[]>('/admin/users?' + params, { signal }, '获取用户列表失败');
    if (!Array.isArray(data)) return data;

    // Older deployments return every account even when pagination is requested.
    const filtered = filterUsers(data, role, query);
    const current = clampPage(page, pageCount(filtered.length, pageSize));
    return {
      page: current, pageSize, total: filtered.length, counts: countUsersByRole(data),
      users: paginateSlice(filtered, current, pageSize),
    };
  },

  async createAdminUser(username: string, password: string, role: UserRole): Promise<User> {
    return request<User>(`/admin/users`, { method: 'POST', body: JSON.stringify({ username, password, role }) }, '添加用户失败');
  },

  async updateAdminUserStatus(id: string, status: number): Promise<void> {
    await request<void>(`/admin/users/${id}/status`, { method: 'PUT', body: JSON.stringify({ status }) }, '更新用户状态失败');
  },

  async updateAdminUserRole(id: string, role: UserRole): Promise<void> {
    await request<void>(`/admin/users/${id}/role`, { method: 'PUT', body: JSON.stringify({ role }) }, '更新用户角色失败');
  },

  async resetAdminUserPassword(id: string, newPassword: string): Promise<void> {
    await request<void>(`/admin/users/${id}/reset-password`, { method: 'PUT', body: JSON.stringify({ newPassword }) }, '重置密码失败');
  },

  async deleteAdminUser(id: string): Promise<void> {
    await request<void>(`/admin/users/${id}`, { method: 'DELETE' }, '删除用户失败');
  },

  async backupDatabase(): Promise<Blob> {
    const token = localStorage.getItem('zy_auth_token');
    const headers: Record<string, string> = {};
    if (token) {
      headers['Authorization'] = `Bearer ${token}`;
    }
    const res = await authFetch(`${BASE_URL}/admin/backup`, {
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
    return (await request<WatchHistory[]>(`/history?limit=${limit}`, {}, '获取观看历史失败')) || [];
  },

  async getVideoWatchHistory(title: string, episode?: string, signal?: AbortSignal): Promise<WatchHistory[]> {
    const params = new URLSearchParams({ title });
    if (episode) params.set('episode', episode);
    return (await request<WatchHistory[]>('/history/item?' + params, { signal }, '获取剧集播放进度失败')) || [];
  },

  async saveWatchHistory(item: {
    videoTitle: string;
    episodeName: string;
    sourceName: string;
    progressSeconds: number;
    durationSeconds: number;
    poster?: string;
  }): Promise<WatchHistory> {
    return request<WatchHistory>(`/history`, { method: 'POST', body: JSON.stringify(item) }, '保存播放进度失败');
  },

  async deleteWatchHistory(id: string): Promise<void> {
    const res = await authFetch(`${BASE_URL}/history/${encodeURIComponent(id)}`, {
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
    await request<void>(`/history`, { method: 'DELETE' }, '清空历史记录失败');
  },
};
