import React, { useEffect, useState, useMemo, useRef, useCallback } from 'react';
import {
  Download,
  Pause,
  Play,
  Trash2,
  CheckCircle2,
  AlertTriangle,
  Film,
  HardDrive,
  RefreshCw,
  Clock,
  ExternalLink,
  Layers,
  Search,
  Sparkles,
  ChevronLeft,
  ChevronRight,
  Folder,
  CheckSquare,
  Square,
  X,
  Bell,
  LayoutList,
  List,
  ChevronDown,
  ChevronUp,
  CheckCheck,
  ArrowUp,
  ArrowDown,
  ArrowUpDown,
  Loader2,
  Copy,
  Link2,
  Gauge,
  Upload,
  FileJson,
  Tv,
} from 'lucide-react';
import { DownloadTask, DownloadEvent, VideoDetail, Episode, DiskSpaceInfo } from '../types';
import { api } from '../services/api';
import { useToast } from '../components/Toast';
import { useAuth } from '../context/AuthContext';
import { SeriesAccordionCard, GroupedSeries } from '../components/SeriesAccordionCard';
import { processAutoMergeBatches } from '../utils/autoMerge';
import { compareEpisodeNames } from '../utils/episode';

// Lazy load modals and video player to optimize bundle size
const VideoPlayerModal = React.lazy(() => import('../components/VideoPlayerModal'));
const MergeEpisodesModal = React.lazy(() =>
  import('../components/MergeEpisodesModal').then((m) => ({ default: m.MergeEpisodesModal }))
);
const SwitchSourceModal = React.lazy(() =>
  import('../components/SwitchSourceModal').then((m) => ({ default: m.SwitchSourceModal }))
);

type FilterTab = 'all' | 'downloading' | 'completed' | 'failed' | 'other';

interface TaskCounts {
  all: number;
  downloading: number;
  completed: number;
  failed: number;
  other: number;
}

const computeTaskCounts = (list: DownloadTask[]): TaskCounts => ({
  all: list.length,
  downloading: list.filter((t) => t.status === 'downloading' || t.status === 'merging').length,
  completed: list.filter((t) => t.status === 'completed').length,
  failed: list.filter((t) => t.status === 'failed').length,
  other: list.filter((t) => t.status === 'paused' || t.status === 'pending').length,
});

const sameTaskCounts = (a: TaskCounts, b: TaskCounts) =>
  a.all === b.all &&
  a.downloading === b.downloading &&
  a.completed === b.completed &&
  a.failed === b.failed &&
  a.other === b.other;
type SortByField = 'createdAt' | 'progress' | 'speed' | 'size' | 'title';
type SortOrder = 'desc' | 'asc';

export const DownloadsPage: React.FC = () => {
  const { user, isAdmin, openLoginModal } = useAuth();
  const { success, error, info } = useToast();
  const [tasks, setTasks] = useState<DownloadTask[]>([]);
  const [loading, setLoading] = useState(true);
  const [filterTab, setFilterTab] = useState<FilterTab>('all');
  const filterTabRef = useRef(filterTab);
  filterTabRef.current = filterTab;
  const [taskCounts, setTaskCounts] = useState<{
    all: number;
    downloading: number;
    completed: number;
    failed: number;
    other: number;
  }>({ all: 0, downloading: 0, completed: 0, failed: 0, other: 0 });
  const [searchText, setSearchText] = useState('');
  const [debouncedSearchText, setDebouncedSearchText] = useState('');
  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedSearchText(searchText);
    }, 250);
    return () => clearTimeout(timer);
  }, [searchText]);

  // View mode: 'grouped' (按剧集折叠/聚合视图) vs 'flat' (平铺列表视图)
  const [viewMode, setViewMode] = useState<'grouped' | 'flat'>(() => {
    try {
      return (localStorage.getItem('zy_downloads_view_mode') as 'grouped' | 'flat') || 'grouped';
    } catch (_) {
      return 'grouped';
    }
  });

  // Series accordion expansion state
  const [expandedSeries, setExpandedSeries] = useState<Set<string>>(new Set());

  // Multi-dimensional sort state
  const [sortBy, setSortBy] = useState<SortByField>(() => {
    try {
      const saved = localStorage.getItem('zy_downloads_sort_by') as SortByField;
      if (['createdAt', 'progress', 'speed', 'size', 'title'].includes(saved)) {
        return saved;
      }
    } catch (_) {}
    return 'createdAt';
  });

  const [sortOrder, setSortOrder] = useState<SortOrder>(() => {
    try {
      const saved = localStorage.getItem('zy_downloads_sort_order') as SortOrder;
      if (saved === 'asc' || saved === 'desc') {
        return saved;
      }
    } catch (_) {}
    return 'desc';
  });

  // Pagination
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const [totalServerTasks, setTotalServerTasks] = useState<number | null>(null);
  const isServerPaged = (filterTab === 'completed' || filterTab === 'failed') && totalServerTasks !== null;
  const currentPageRef = useRef(currentPage);
  currentPageRef.current = currentPage;
  const pageSizeRef = useRef(pageSize);
  pageSizeRef.current = pageSize;
  const debouncedSearchTextRef = useRef(debouncedSearchText);
  debouncedSearchTextRef.current = debouncedSearchText;
  // Mirror of the task list so the batched SSE flush can compute the next state
  // without doing work inside a setTasks updater (React runs updaters during render).
  const tasksRef = useRef<DownloadTask[]>(tasks);
  tasksRef.current = tasks;
  // Sequence number for list requests, so a stale response cannot overwrite a newer one.
  const fetchSeqRef = useRef(0);
  // Short-lived, media-only credential for /downloads URLs (see api.getMediaToken).
  const mediaTokenRef = useRef<string | null>(null);

  // Clear selection when tab changes to avoid accidental actions on other tabs
  useEffect(() => {
    setSelectedTaskIds(new Set());
  }, [filterTab]);

  // Global speed limit setting & quick modal
  const [maxDownloadSpeedMB, setMaxDownloadSpeedMB] = useState<number>(0);
  const [showSpeedModal, setShowSpeedModal] = useState(false);
  const [editingSpeed, setEditingSpeed] = useState<number>(0);
  const [savingSpeed, setSavingSpeed] = useState(false);

  useEffect(() => {
    api.getDiskSpace().then((s) => {
      if (s && s.maxDownloadSpeedMB !== undefined) {
        setMaxDownloadSpeedMB(s.maxDownloadSpeedMB);
      }
    }).catch(() => {});
  }, []);

  const handleOpenSpeedModal = () => {
    setEditingSpeed(maxDownloadSpeedMB);
    setShowSpeedModal(true);
  };

  const handleSaveSpeedLimit = async () => {
    try {
      setSavingSpeed(true);
      const current = await api.getSettings();
      const updated = {
        ...current,
        maxDownloadSpeedMB: Math.max(0, editingSpeed),
      };
      await api.updateSettings(updated);
      setMaxDownloadSpeedMB(updated.maxDownloadSpeedMB);
      setShowSpeedModal(false);
      success(
        updated.maxDownloadSpeedMB > 0
          ? `全局下载限速已设定为 ${updated.maxDownloadSpeedMB} MB/s`
          : '已解除全局下载限速 (不限速)'
      );
    } catch (err: any) {
      error(`更新下载限速失败: ${err.message || '网络异常'}`);
    } finally {
      setSavingSpeed(false);
    }
  };

  // Multi-selection state
  const [selectedTaskIds, setSelectedTaskIds] = useState<Set<string>>(new Set());

  // Delete modal state
  const [deletingTasks, setDeletingTasks] = useState<DownloadTask[] | null>(null);
  const [deleteOperating, setDeleteOperating] = useState(false);

  // Switch source modal state
  const [switchingTask, setSwitchingTask] = useState<DownloadTask | null>(null);

  // In-app video player state
  const [playingDetail, setPlayingDetail] = useState<VideoDetail | null>(null);
  const [playingInitialEp, setPlayingInitialEp] = useState<Episode | undefined>(undefined);

  // Notification state
  const [notifPermission, setNotifPermission] = useState<NotificationPermission>(() => {
    if (typeof window !== 'undefined' && 'Notification' in window) {
      return Notification.permission;
    }
    return 'default';
  });

  const handleEnableNotifications = async () => {
    if (typeof window !== 'undefined' && 'Notification' in window) {
      try {
        const p = await Notification.requestPermission();
        setNotifPermission(p);
        if (p === 'granted') {
          success('已开启桌面通知！下载完成或合集就绪时将自动提醒您。');
          try {
            new Notification('下载中心系统通知已开启', {
              body: '当视频下载完成或剧集合并就绪时，系统将通过桌面通知实时提醒您。',
            });
          } catch (_) {}
        } else if (p === 'denied') {
          error('桌面通知权限已被禁用，请在浏览器地址栏网站设置中允许通知。');
        }
      } catch (err: any) {
        error(`申请权限失败: ${err.message || err}`);
      }
    } else {
      info('当前浏览器不支持 HTML5 Notification API');
    }
  };

  // Merge modal
  const [showMergeModal, setShowMergeModal] = useState(false);
  const [mergeCompletedTasks, setMergeCompletedTasks] = useState<DownloadTask[]>([]);
  const [mergeInitialTitle, setMergeInitialTitle] = useState<string | undefined>(undefined);
  const [mergeLoading, setMergeLoading] = useState(false);

  const handleOpenMergeModal = async (initialTitle?: string) => {
    setMergeLoading(true);
    try {
      const all = await api.getDownloadTasks();
      const comp = (all || []).filter(
        (t) => t.status === 'completed' && t.sourceName !== '本地合并' && !t.episode.includes('合并')
      );
      if (comp.length < 2) {
        info('合并至少需要 2 个未合并的已完成分集');
        return;
      }
      setMergeCompletedTasks(comp);
      setMergeInitialTitle(initialTitle);
      setShowMergeModal(true);
    } catch (err: any) {
      error(`获取已完成分集列表失败: ${err.message || err}`);
    } finally {
      setMergeLoading(false);
    }
  };

  // Disk space quota state
  const [diskSpaceData, setDiskSpaceData] = useState<{
    diskSpace: DiskSpaceInfo;
    minFreeDiskGB?: number;
    downloadDir?: string;
  } | null>(null);

  const fetchDiskSpace = async () => {
    if (!user) return;
    try {
      const data = await api.getDiskSpace();
      setDiskSpaceData(data);
      if (data && data.maxDownloadSpeedMB !== undefined) {
        setMaxDownloadSpeedMB(data.maxDownloadSpeedMB);
      }
    } catch (_) {}
  };

  const triggerAutoMergeCheck = useCallback(async () => {
    try {
      const all = await api.getDownloadTasks();
      if (all && all.length > 0) {
        processAutoMergeBatches(
          all,
          (t) => success(`剧集「${t}」分集已全部下载完成，已自动触发无缝合并`),
          (err) => error(`自动合并失败: ${err}`),
          user?.id
        );
      }
    } catch (_) {}
  }, [user?.id]);

  const fetchTasks = async (
    overrideTab = filterTab,
    page = currentPage,
    size = pageSize,
    searchQuery = debouncedSearchText
  ) => {
    // Fast tab switches, SSE resyncs and auth changes can leave several list requests in
    // flight at once. Without a sequence number a slow, older response used to land last
    // and replace the list of the tab the user had already moved to.
    const seq = ++fetchSeqRef.current;
    if (!user && !localStorage.getItem('zy_auth_token')) {
      setTasks([]);
      setLoading(false);
      return;
    }
    try {
      if (overrideTab === 'completed' || overrideTab === 'failed') {
        const pagedData = await api.getDownloadTasksPaged({
          page,
          limit: size,
          status: overrideTab,
          kw: searchQuery.trim() || undefined,
        });
        if (seq !== fetchSeqRef.current) return;

        const total = pagedData.total ?? 0;
        const maxPage = Math.max(1, Math.ceil(total / size));
        if (page > maxPage) {
          setCurrentPage(maxPage);
          if (total > 0) {
            return fetchTasks(overrideTab, maxPage, size, searchQuery);
          }
        }

        setTasks(pagedData.tasks || []);
        tasksRef.current = pagedData.tasks || [];
        setTotalServerTasks(pagedData.total ?? null);
        if (pagedData.counts && !searchQuery.trim()) {
          setTaskCounts(pagedData.counts);
        } else if (pagedData.total !== undefined && pagedData.total !== null && !searchQuery.trim()) {
          setTaskCounts((prev) => ({
            ...prev,
            [overrideTab]: pagedData.total,
          }));
        }
      } else {
        const data = await api.getDownloadTasks();
        if (seq !== fetchSeqRef.current) return;
        setTasks(data || []);
        tasksRef.current = data || [];
        setTotalServerTasks(null);
        if (data) {
          setTaskCounts(computeTaskCounts(data));
        }
      }
    } catch (err) {
      if (seq === fetchSeqRef.current) console.error('Failed to fetch tasks:', err);
    } finally {
      // The recursive re-fetch above bumps the sequence, so only the newest call may
      // clear the loading state.
      if (seq === fetchSeqRef.current) setLoading(false);
    }
    if (seq === fetchSeqRef.current) fetchDiskSpace();
  };

  // Reset pagination to page 1 whenever filter criteria (tab, search query, or page size) change
  const prevFilterRef = useRef({ filterTab, debouncedSearchText, pageSize });
  useEffect(() => {
    if (
      prevFilterRef.current.filterTab !== filterTab ||
      prevFilterRef.current.debouncedSearchText !== debouncedSearchText ||
      prevFilterRef.current.pageSize !== pageSize
    ) {
      prevFilterRef.current = { filterTab, debouncedSearchText, pageSize };
      setCurrentPage(1);
    }
  }, [filterTab, debouncedSearchText, pageSize]);

  useEffect(() => {
    fetchTasks(filterTab, currentPage, pageSize, debouncedSearchText);
  }, [filterTab, currentPage, pageSize, debouncedSearchText]);

  // Run the client-side auto-merge queue once per session instead of on every list
  // refresh, which used to cost an extra full task fetch on each tab/search/page change.
  useEffect(() => {
    triggerAutoMergeCheck();
  }, [triggerAutoMergeCheck]);

  useEffect(() => {
    let cancelled = false;
    let lastLoadedAt = 0;
    const loadMediaToken = async (force = true) => {
      if (!user && !localStorage.getItem('zy_auth_token')) return;
      // Foreground switches are frequent; only re-fetch once the cached token is old enough.
      if (!force && Date.now() - lastLoadedAt < 5 * 60 * 1000) return;
      try {
        const data = await api.getMediaToken();
        if (!cancelled && data && data.token) {
          mediaTokenRef.current = data.token;
          lastLoadedAt = Date.now();
        }
      } catch (_) {
        // Fall back to the session token when media tokens are unavailable.
      }
    };
    void loadMediaToken();
    const handleAuthChanged = () => void loadMediaToken();
    window.addEventListener('zy_auth_changed', handleAuthChanged);

    // Media tokens expire after 12 hours. A tab left open longer than that would build
    // playback URLs from a dead token and fail with 401, so refresh well before expiry
    // and again when the tab returns to the foreground (after sleep, timers are throttled).
    const refreshTimer = window.setInterval(() => void loadMediaToken(), 6 * 60 * 60 * 1000);
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'visible') void loadMediaToken(false);
    };
    document.addEventListener('visibilitychange', handleVisibilityChange);

    return () => {
      cancelled = true;
      window.clearInterval(refreshTimer);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      window.removeEventListener('zy_auth_changed', handleAuthChanged);
    };
  }, [user?.id]);

  useEffect(() => {
    // Background fetch to populate tab summary badges on initial mount
    api.getDownloadTasks().then((all) => {
      if (all) {
        setTaskCounts(computeTaskCounts(all));
      }
    }).catch(() => {});

    const handleAuthChanged = () => {
      setCurrentPage(1);
      fetchTasks(filterTabRef.current, 1, pageSizeRef.current, debouncedSearchTextRef.current);
    };
    window.addEventListener('zy_auth_changed', handleAuthChanged);

    // High-performance event batching: buffer high-frequency SSE progress updates
    // to avoid React state thrashing when dozens of tasks download simultaneously
    const pendingEvents = new Map<string, DownloadEvent>();
    let rafId: number | null = null;
    let throttleTimer: any = null;
    let refreshUnknownTimer: any = null;

    const scheduleRefreshUnknownTasks = () => {
      if (refreshUnknownTimer) return;
      refreshUnknownTimer = setTimeout(() => {
        refreshUnknownTimer = null;
        fetchTasks(filterTabRef.current, currentPageRef.current, pageSizeRef.current, debouncedSearchTextRef.current);
      }, 1000);
    };

    const flushPendingEvents = () => {
      rafId = null;
      if (pendingEvents.size === 0) return;

      const eventsBatch = new Map(pendingEvents);
      pendingEvents.clear();

      const currentTab = filterTabRef.current;
      const isServerPagedNow = currentTab === 'completed' || currentTab === 'failed';
      if (isServerPagedNow) {
        // Server-paged views cannot be patched in place: a row may belong on another page
        // and the server-side totals change with every transition, so reload the page.
        scheduleRefreshUnknownTasks();
        return;
      }

      const prevTasks = tasksRef.current;
      const taskMap = new Map<string, DownloadTask>();
      for (const t of prevTasks) {
        taskMap.set(t.id, t);
      }

      const newDiscoveredTasks: DownloadTask[] = [];
      let hasChanges = false;

      eventsBatch.forEach((event, taskId) => {
        const existing = taskMap.get(taskId);
        if (!existing) {
          // Unmapped task discovered via SSE: schedule a background sync to fetch genuine DB record
          scheduleRefreshUnknownTasks();
          hasChanges = true;
          newDiscoveredTasks.push({
            id: event.taskId,
            userId: event.userId || '',
            username: '',
            title: event.title,
            episode: event.episode,
            sourceName: '',
            sourceUrl: '',
            filePath: '',
            relativePath: '',
            tempDir: '',
            status: event.status,
            progress: event.progress,
            speedBytesSec: event.speedBytesSec || 0,
            downloadedSegments: event.downloadedSegments || 0,
            totalSegments: event.totalSegments || 0,
            totalBytes: event.totalBytes || 0,
            errorMsg: event.errorMsg || '',
            createdAt: new Date().toISOString(),
            updatedAt: new Date().toISOString(),
          });
          return;
        }

        const nextSpeed = event.speedBytesSec ?? existing.speedBytesSec;
        const nextDownloaded = event.downloadedSegments ?? existing.downloadedSegments;
        const nextTotal = event.totalSegments ?? existing.totalSegments;
        const nextBytes = event.totalBytes ?? existing.totalBytes;
        const nextError = event.errorMsg ?? existing.errorMsg;

        if (
          existing.status !== event.status ||
          Math.abs(existing.progress - event.progress) >= 0.05 ||
          existing.speedBytesSec !== nextSpeed ||
          existing.downloadedSegments !== nextDownloaded ||
          existing.totalSegments !== nextTotal ||
          existing.totalBytes !== nextBytes ||
          existing.errorMsg !== nextError
        ) {
          hasChanges = true;
          taskMap.set(taskId, {
            ...existing,
            status: event.status,
            progress: event.progress,
            speedBytesSec: nextSpeed,
            downloadedSegments: nextDownloaded,
            totalSegments: nextTotal,
            totalBytes: nextBytes,
            errorMsg: nextError,
          });
        }
      });

      if (!hasChanges) return;

      const updated: DownloadTask[] = [];
      if (newDiscoveredTasks.length > 0) {
        updated.push(...newDiscoveredTasks);
      }
      for (const t of prevTasks) {
        updated.push(taskMap.get(t.id) || t);
      }

      tasksRef.current = updated;
      setTasks(updated);
      // Tab badges follow the same list. Skip the update when the numbers are unchanged so
      // the ~120ms progress flush does not re-render the whole page.
      setTaskCounts((prev) => {
        const next = computeTaskCounts(updated);
        return sameTaskCounts(prev, next) ? prev : next;
      });
    };

    const unsubscribe = api.subscribeDownloadEvents((event: DownloadEvent) => {
      pendingEvents.set(event.taskId, event);

      // Critical transitions (completed / failed / paused) flush immediately for instant responsiveness
      if (
        event.status === 'completed' ||
        event.status === 'failed' ||
        event.status === 'paused' ||
        event.status === 'merging'
      ) {
        if (event.status === 'completed') {
          triggerAutoMergeCheck();
        }
        if (rafId) cancelAnimationFrame(rafId);
        flushPendingEvents();
        return;
      }

      // Progress updates throttled to ~120ms intervals
      if (!rafId && !throttleTimer) {
        throttleTimer = setTimeout(() => {
          throttleTimer = null;
          rafId = requestAnimationFrame(flushPendingEvents);
        }, 120);
      }
    });

    return () => {
      window.removeEventListener('zy_auth_changed', handleAuthChanged);
      unsubscribe();
      if (refreshUnknownTimer) clearTimeout(refreshUnknownTimer);
      if (throttleTimer) clearTimeout(throttleTimer);
      if (rafId) cancelAnimationFrame(rafId);
    };
  }, [user?.id]);

  // After an SSE reconnect, re-fetch the current view to recover any terminal events
  // (completed/failed/merging) that were lost while the connection was down.
  useEffect(() => {
    if (!user) return;
    const handleSSEReconnected = () => {
      fetchTasks(filterTabRef.current, currentPageRef.current, pageSizeRef.current, debouncedSearchTextRef.current);
    };
    window.addEventListener('zy_sse_reconnected', handleSSEReconnected);
    return () => window.removeEventListener('zy_sse_reconnected', handleSSEReconnected);
  }, [user, filterTab, currentPage, pageSize]);

  useEffect(() => {
    if (!deletingTasks) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        setDeletingTasks(null);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [deletingTasks]);

  const handlePause = async (id: string) => {
    try {
      await api.pauseTask(id);
      fetchTasks();
      info('任务已暂停');
    } catch (err: any) {
      error(`暂停失败: ${err.message || err}`);
    }
  };

  const handleResume = async (id: string) => {
    try {
      await api.resumeTask(id);
      fetchTasks();
      info('任务已开始调度下载');
    } catch (err: any) {
      error(`恢复失败: ${err.message || err}`);
    }
  };

  const handleRetry = async (id: string) => {
    try {
      await api.retryTask(id);
      fetchTasks();
      info('任务已加入重试调度队列');
    } catch (err: any) {
      error(`重试失败: ${err.message || err}`);
    }
  };

  const handleTop = async (id: string) => {
    try {
      await api.topTask(id);
      fetchTasks();
      success('任务已置顶并优先调度下载');
    } catch (err: any) {
      error(`置顶失败: ${err.message || err}`);
    }
  };

  // Toggle selection
  const toggleSelectTask = (id: string) => {
    const next = new Set(selectedTaskIds);
    if (next.has(id)) {
      next.delete(id);
    } else {
      next.add(id);
    }
    setSelectedTaskIds(next);
  };

  // Batch actions via atomic backend endpoint
  const handlePauseAll = async () => {
    try {
      const res = await api.batchActionTasks('pause');
      fetchTasks();
      info(`已暂停 ${res.affected} 个下载任务`);
    } catch (err: any) {
      error(`批量暂停失败: ${err.message || err}`);
    }
  };

  const handleResumeAll = async () => {
    try {
      const res = await api.batchActionTasks('resume');
      fetchTasks();
      success(`已恢复 ${res.affected} 个下载任务`);
    } catch (err: any) {
      error(`批量恢复失败: ${err.message || err}`);
    }
  };

  const handleRetryAllFailed = async () => {
    try {
      const res = await api.batchActionTasks('retry');
      fetchTasks();
      info(`已将 ${res.affected} 个失败任务重新加入下载调度队列`);
    } catch (err: any) {
      error(`批量重试失败: ${err.message || err}`);
    }
  };

  const handleCopyPath = (path: string) => {
    if (!path) return;
    navigator.clipboard.writeText(path).then(
      () => success('已复制本地文件绝对路径至剪贴板'),
      () => error('复制失败，请手动复制')
    );
  };

  const handleOpenFolder = async (taskId: string) => {
    try {
      await api.openTaskFolder(taskId);
      success('已在系统资源管理器中定位选中该文件');
    } catch (err: any) {
      error(`打开目录失败: ${err.message || err}`);
    }
  };

  const handleCopyUrl = (url: string) => {
    if (!url) return;
    navigator.clipboard.writeText(url).then(
      () => info('已复制视频流源地址至剪贴板'),
      () => error('复制失败，请手动复制')
    );
  };

  const getFullStreamUrl = (task: DownloadTask): string => {
    const rawUrl = getVideoStreamUrl(task);
    if (!rawUrl) return '';
    if (rawUrl.startsWith('http://') || rawUrl.startsWith('https://')) return rawUrl;
    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    return `${origin}${rawUrl.startsWith('/') ? '' : '/'}${rawUrl}`;
  };

  const handleCopyStreamUrl = (task: DownloadTask) => {
    const url = getFullStreamUrl(task);
    if (!url) return;
    navigator.clipboard.writeText(url).then(
      () => success('已复制本地串流播放地址至剪贴板，支持直接粘贴至 PotPlayer / VLC / Infuse 播放'),
      () => error('复制失败，请手动复制')
    );
  };

  const handleClearCompleted = async () => {
    let completed = tasks.filter((t) => t.status === 'completed');
    if ((totalServerTasks && totalServerTasks > completed.length) || completed.length < (taskCounts.completed || 0)) {
      try {
        const all = await api.getDownloadTasks();
        completed = all.filter((t) => t.status === 'completed');
      } catch (_) {}
    }
    if (completed.length === 0) {
      info('当前没有已完成的任务');
      return;
    }
    setDeletingTasks(completed);
  };

  const handleClearFailed = async () => {
    let failed = tasks.filter((t) => t.status === 'failed');
    if ((totalServerTasks && totalServerTasks > failed.length) || failed.length < (taskCounts.failed || 0)) {
      try {
        const all = await api.getDownloadTasks();
        failed = all.filter((t) => t.status === 'failed');
      } catch (_) {}
    }
    if (failed.length === 0) {
      info('当前没有失败的任务');
      return;
    }
    setDeletingTasks(failed);
  };

  // Batch actions on selected tasks
  const handleBatchDeleteSelected = async () => {
    if (selectedTaskIds.size === 0) return;
    let selected = tasks.filter((t) => selectedTaskIds.has(t.id));
    if (selected.length < selectedTaskIds.size) {
      try {
        const all = await api.getDownloadTasks();
        selected = all.filter((t) => selectedTaskIds.has(t.id));
      } catch (_) {
        const found = new Set(selected.map((t) => t.id));
        for (const id of selectedTaskIds) {
          if (!found.has(id)) {
            selected.push({
              id,
              title: '跨页选中任务',
              episode: id.slice(0, 8),
              status: filterTab === 'completed' ? 'completed' : 'pending',
            } as DownloadTask);
          }
        }
      }
    }
    setDeletingTasks(selected);
  };

  const handleBatchPauseSelected = async () => {
    if (selectedTaskIds.size === 0) return;
    try {
      const res = await api.batchActionTasks('pause', Array.from(selectedTaskIds));
      fetchTasks();
      info(`已成功暂停选中的 ${res.affected} 个任务`);
    } catch (err: any) {
      error(`批量暂停失败: ${err.message || err}`);
    }
  };

  const handleBatchResumeSelected = async () => {
    if (selectedTaskIds.size === 0) return;
    try {
      const res = await api.batchActionTasks('resume', Array.from(selectedTaskIds));
      fetchTasks();
      success(`已成功开始调度选中的 ${res.affected} 个任务`);
    } catch (err: any) {
      error(`批量恢复失败: ${err.message || err}`);
    }
  };

  const handleBatchRetrySelected = async () => {
    if (selectedTaskIds.size === 0) return;
    try {
      const res = await api.batchActionTasks('retry', Array.from(selectedTaskIds));
      fetchTasks();
      info(`已将选中的 ${res.affected} 个任务重新加入调度队列`);
    } catch (err: any) {
      error(`批量重试失败: ${err.message || err}`);
    }
  };

  const handleConfirmDelete = async (deleteFile: boolean) => {
    if (!deletingTasks || deletingTasks.length === 0) return;
    setDeleteOperating(true);
    try {
      const ids = deletingTasks.map((t) => t.id);
      const res = await api.batchActionTasks('delete', ids, deleteFile);
      success(
        deleteFile
          ? `已彻底删除 ${res.affected} 个任务并释放本地磁盘空间`
          : `已清理 ${res.affected} 个任务记录（本地视频文件完好保留）`
      );
      setSelectedTaskIds((prev) => {
        const next = new Set(prev);
        ids.forEach((id) => next.delete(id));
        return next;
      });
      setDeletingTasks(null);
      fetchTasks();
    } catch (err: any) {
      error(`删除失败: ${err.message || err}`);
    } finally {
      setDeleteOperating(false);
    }
  };

  const handleBatchCopyUrls = async () => {
    if (selectedTaskIds.size === 0) return;
    let selected = tasks.filter((t) => selectedTaskIds.has(t.id));
    if (selected.length < selectedTaskIds.size) {
      try {
        const all = await api.getDownloadTasks();
        selected = all.filter((t) => selectedTaskIds.has(t.id));
      } catch (_) {}
    }
    if (selected.length === 0) return;

    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    const lines = selected.map((t) => {
      let url = '';
      if (t.status === 'completed') {
        const streamPath = getVideoStreamUrl(t, true);
        url = streamPath.startsWith('http') ? streamPath : `${origin}${streamPath}`;
      } else {
        url = t.sourceUrl || (getVideoStreamUrl(t, false).startsWith('http') ? getVideoStreamUrl(t, false) : `${origin}${getVideoStreamUrl(t, false)}`);
      }
      return `${t.title} - ${t.episode}: ${url}`;
    });

    const textToCopy = lines.join('\n');
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        await navigator.clipboard.writeText(textToCopy);
      } else {
        const textarea = document.createElement('textarea');
        textarea.value = textToCopy;
        document.body.appendChild(textarea);
        textarea.select();
        document.execCommand('copy');
        document.body.removeChild(textarea);
      }
      success(`已复制 ${selected.length} 个任务的播放/下载链接至剪贴板`);
    } catch (err: any) {
      error(`复制失败: ${err.message || err}`);
    }
  };

  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const handleExportTasks = async () => {
    let tasksToExport = tasks;

    // 1. If user explicitly selected tasks, export selected tasks (resolving cross-page if needed)
    if (selectedTaskIds.size > 0) {
      let selected = tasks.filter((t) => selectedTaskIds.has(t.id));
      if (selected.length < selectedTaskIds.size) {
        try {
          const all = await api.getDownloadTasks();
          selected = all.filter((t) => selectedTaskIds.has(t.id));
        } catch (_) {}
      }
      tasksToExport = selected;
    } else if ((totalServerTasks && totalServerTasks > tasks.length) || (taskCounts.all && taskCounts.all > tasks.length)) {
      // 2. If server has more tasks than current page, fetch all tasks for full backup
      try {
        const all = await api.getDownloadTasks();
        if (all && all.length > 0) {
          tasksToExport = all;
        }
      } catch (err: any) {
        console.warn('Failed to fetch full task list for export, falling back to current page:', err);
      }
    }

    if (tasksToExport.length === 0) {
      info('当前暂无下载任务可供导出');
      return;
    }
    const exportData = {
      version: 1,
      exportedAt: new Date().toISOString(),
      taskCount: tasksToExport.length,
      tasks: tasksToExport.map((t) => ({
        title: t.title,
        episode: t.episode,
        sourceUrl: t.sourceUrl,
        sourceName: t.sourceName,
      })),
    };
    const blob = new Blob([JSON.stringify(exportData, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    const dateStr = new Date().toISOString().slice(0, 10);
    a.download = `ziyuan-tasks-${dateStr}.json`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    // Keep the blob alive long enough for slow browsers to start streaming it: revoking
    // after 1s produced truncated / 0-byte downloads on Firefox and Safari.
    setTimeout(() => URL.revokeObjectURL(url), 60000);
    success(
      selectedTaskIds.size > 0
        ? `已成功导出选中的 ${tasksToExport.length} 个下载任务清单`
        : `已成功导出全量 ${tasksToExport.length} 个下载任务清单`
    );
  };

  const handleImportTasks = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    e.target.value = '';
    try {
      const text = await file.text();
      const data = JSON.parse(text);
      let items: any[] = [];
      if (Array.isArray(data)) {
        items = data;
      } else if (data && Array.isArray(data.tasks)) {
        items = data.tasks;
      } else {
        throw new Error('未识别的 JSON 数据格式，请确保是由系统导出的任务清单');
      }

      if (items.length === 0) {
        info('导入的文件中没有包含任何下载任务');
        return;
      }

      // Group tasks by title + sourceName
      const groups = new Map<string, { title: string; sourceName: string; episodes: Episode[] }>();
      for (const item of items) {
        const rawUrl = item.sourceUrl || item.url;
        if (!rawUrl || typeof rawUrl !== 'string' || !rawUrl.trim()) continue;
        const title = item.title?.trim() || '未命名影视';
        const sourceName = item.sourceName?.trim() || '导入线路';
        const epName = item.episode?.trim() || item.episodeName?.trim() || item.name?.trim() || '正片';
        const key = `${title}___${sourceName}`;
        if (!groups.has(key)) {
          groups.set(key, { title, sourceName, episodes: [] });
        }
        groups.get(key)!.episodes.push({
          name: epName,
          url: rawUrl.trim(),
        });
      }

      if (groups.size === 0) {
        error('未能解析到包含有效播放地址的任务');
        return;
      }

      let totalImported = 0;
      for (const group of groups.values()) {
        try {
          const res = await api.createDownloadTasks(group.title, group.sourceName, group.episodes);
          totalImported += res.length;
        } catch (err: any) {
          console.error('Import group failed:', group.title, err);
        }
      }

      if (totalImported > 0) {
        success(`成功批量恢复/导入 ${totalImported} 个下载任务！`);
        fetchTasks();
      } else {
        error('导入任务失败，请检查网络或后端状态');
      }
    } catch (err: any) {
      error(`解析任务文件失败: ${err.message || err}`);
    }
  };

  const formatSpeed = (bytesSec: number) => {
    if (!bytesSec || bytesSec <= 0) return '0 B/s';
    if (bytesSec >= 1024 * 1024) {
      return `${(bytesSec / (1024 * 1024)).toFixed(2)} MB/s`;
    }
    if (bytesSec >= 1024) {
      return `${(bytesSec / 1024).toFixed(1)} KB/s`;
    }
    return `${bytesSec} B/s`;
  };

  const formatBytes = (bytes: number) => {
    if (!bytes || bytes <= 0) return '0 MB';
    if (bytes >= 1024 * 1024 * 1024) {
      return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
    }
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  };

  // Dynamic browser tab title: report real-time downloading speed and active count
  useEffect(() => {
    const activeTasks = tasks.filter(
      (t) => t.status === 'downloading' || t.status === 'merging'
    );
    const activeCount = activeTasks.length;
    const totalSpeed = activeTasks.reduce((acc, t) => acc + (t.speedBytesSec || 0), 0);

    const prevTitle = '影视资源聚合';

    if (activeCount > 0) {
      const speedStr = formatSpeed(totalSpeed);
      document.title = `[${speedStr}] 下载中 (${activeCount}) - 影视资源聚合`;
    } else {
      document.title = '下载管理中心 - 影视资源聚合';
    }

    return () => {
      document.title = prevTitle;
    };
  }, [tasks]);

  // Exponential moving average (EMA) speed smoothing cache for stable ETA prediction
  const smoothedSpeedMapRef = useRef<Map<string, { speed: number; zeroTicks: number }>>(new Map());

  const calculateETA = (task: DownloadTask) => {
    if (task.status !== 'downloading' || task.totalSegments <= 0) {
      smoothedSpeedMapRef.current.delete(task.id);
      return null;
    }
    const remainingSegments = task.totalSegments - task.downloadedSegments;
    if (remainingSegments <= 0) return null;

    const cached = smoothedSpeedMapRef.current.get(task.id);

    let effectiveSpeed: number;
    if (task.speedBytesSec <= 0) {
      if (cached && cached.zeroTicks < 3 && cached.speed > 0) {
        // Short stall/handshake grace period: softly decay speed instead of abruptly wiping ETA
        cached.zeroTicks += 1;
        cached.speed *= 0.8;
        effectiveSpeed = cached.speed;
      } else {
        smoothedSpeedMapRef.current.delete(task.id);
        return null;
      }
    } else {
      const prevSpeed = cached && cached.speed > 0 ? cached.speed : task.speedBytesSec;
      effectiveSpeed = prevSpeed * 0.7 + task.speedBytesSec * 0.3;
      smoothedSpeedMapRef.current.set(task.id, { speed: effectiveSpeed, zeroTicks: 0 });
    }

    if (effectiveSpeed <= 0) return null;

    let remainingBytes: number;
    if (task.totalSegments === 1 && task.totalBytes > 0) {
      // Direct standalone file (.mp4 / .mkv)
      const currentBytes = task.progress > 0 ? (task.totalBytes * task.progress) / 100 : 0;
      remainingBytes = Math.max(0, task.totalBytes - currentBytes);
    } else {
      // M3U8 multi-segment stream
      const avgSegmentBytes =
        task.downloadedSegments > 0 && task.totalBytes > 0
          ? task.totalBytes / task.downloadedSegments
          : 1024 * 1024;
      remainingBytes = remainingSegments * avgSegmentBytes;
    }

    const seconds = Math.round(remainingBytes / effectiveSpeed);

    if (seconds <= 0) return '即将完成';
    if (seconds < 60) return `约 ${seconds} 秒`;
    if (seconds < 3600) {
      const m = Math.floor(seconds / 60);
      const s = seconds % 60;
      return s > 5 ? `约 ${m}分${s}秒` : `约 ${m} 分钟`;
    }
    const h = Math.floor(seconds / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    return m > 0 ? `约 ${h}小时${m}分` : `约 ${h} 小时`;
  };

  const getStatusBadge = (status: string) => {
    switch (status) {
      case 'downloading':
        return (
          <span className="flex items-center space-x-1.5 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/30">
            <span className="h-1.5 w-1.5 rounded-full bg-emerald-400 animate-ping" />
            <span>下载中</span>
          </span>
        );
      case 'merging':
        return (
          <span className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-amber-500/10 text-amber-400 border border-amber-500/30">
            正在合并/转码 MP4
          </span>
        );
      case 'completed':
        return (
          <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-indigo-500/10 text-indigo-400 border border-indigo-500/30">
            <CheckCircle2 className="h-3 w-3" />
            <span>已完成</span>
          </span>
        );
      case 'paused':
        return (
          <span className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-slate-800 text-slate-400 border border-slate-700">
            已暂停
          </span>
        );
      case 'failed':
        return (
          <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-rose-500/10 text-rose-400 border border-rose-500/30">
            <AlertTriangle className="h-3 w-3" />
            <span>下载失败</span>
          </span>
        );
      default:
        return (
          <span className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-slate-800 text-slate-400">
            排队中
          </span>
        );
    }
  };

  const getVideoStreamUrl = (task: DownloadTask, forDownload = false) => {
    let base = '';
    if (task.relativePath) {
      base = `/downloads/${task.relativePath.split('/').map(encodeURIComponent).join('/')}`;
    } else if (task.filePath) {
      const fileName = task.filePath.split(/[\\/]/).pop() || '';
      base = fileName ? `/downloads/${encodeURIComponent(fileName)}` : '';
    } else {
      return '';
    }
    if (!base) return '';
    const params = new URLSearchParams();
    // Prefer the short-lived media token: this URL is written to access logs, browser
    // history and the clipboard, so it must not carry the full session JWT.
    const mediaToken = mediaTokenRef.current;
    const sessionToken = localStorage.getItem('zy_auth_token');
    if (mediaToken) {
      params.set('mt', mediaToken);
    } else if (sessionToken) {
      params.set('token', sessionToken);
    }
    if (forDownload) params.set('download', '1');
    const qs = params.toString();
    return qs ? `${base}?${qs}` : base;
  };

  const handlePlayTask = async (task: DownloadTask) => {
    let activeTask = task;
    if (!activeTask.filePath && !activeTask.relativePath) {
      try {
        const fresh = await api.getDownloadTask(task.id);
        if (fresh && (fresh.filePath || fresh.relativePath)) {
          activeTask = fresh;
          setTasks((prev) => prev.map((t) => (t.id === fresh.id ? fresh : t)));
        }
      } catch (_) {}
    }

    const cleanTitle = activeTask.title.trim();
    let sameSeriesTasks: DownloadTask[] = [];

    // If server-paged, fetch all completed episodes of this series to supply the full playlist
    if (isServerPaged) {
      try {
        const res = await api.getDownloadTasksPaged({
          status: 'completed',
          kw: cleanTitle,
          limit: 300,
        });
        if (res.tasks && res.tasks.length > 0) {
          sameSeriesTasks = res.tasks
            .filter((t) => t.status === 'completed' && t.title.trim() === cleanTitle)
            .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
        }
      } catch (_) {}
    }

    if (sameSeriesTasks.length === 0) {
      sameSeriesTasks = tasks
        .filter((t) => t.status === 'completed' && t.title.trim() === cleanTitle)
        .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    }

    const epList = sameSeriesTasks.length > 0 ? sameSeriesTasks : [activeTask];
    const detail: VideoDetail = {
      sourceId: activeTask.sourceName || 'local',
      sourceName: activeTask.sourceName || '本地视频',
      vodId: activeTask.id,
      vodName: activeTask.title,
      typeName: '本地已下载',
      vodPic: '',
      vodActor: '',
      vodRemarks: `共 ${epList.length} 集已就绪`,
      vodYear: '',
      vodArea: '',
      vodContent: `本地视频文件：${activeTask.relativePath || activeTask.filePath}`,
      playlists: [
        {
          from: 'local',
          playerName: '本地已下载分集',
          episodes: epList.map((t) => ({
            name: t.episode,
            url: getVideoStreamUrl(t),
          })),
        },
      ],
    };
    setPlayingInitialEp({
      name: activeTask.episode,
      url: getVideoStreamUrl(activeTask),
    });
    setPlayingDetail(detail);
  };

  // Filter tasks by tab and debounced search text for fluid non-blocking UI responsiveness
  const filteredTasks = useMemo(() => {
    const q = debouncedSearchText.trim().toLowerCase();
    return tasks.filter((t) => {
      // Tab filter
      if (filterTab === 'downloading' && t.status !== 'downloading' && t.status !== 'merging') {
        return false;
      }
      if (filterTab === 'completed' && t.status !== 'completed') {
        return false;
      }
      if (filterTab === 'failed' && t.status !== 'failed') {
        return false;
      }
      if (
        filterTab === 'other' &&
        t.status !== 'paused' &&
        t.status !== 'pending'
      ) {
        return false;
      }

      // Search text filter
      if (q) {
        return (
          t.title.toLowerCase().includes(q) ||
          t.episode.toLowerCase().includes(q) ||
          t.sourceName.toLowerCase().includes(q)
        );
      }

      return true;
    });
  }, [tasks, filterTab, debouncedSearchText]);

  // Derived sorted tasks for flat view
  const sortedTasks = useMemo(() => {
    const list = [...filteredTasks];
    list.sort((a, b) => {
      let cmp = 0;
      switch (sortBy) {
        case 'progress':
          cmp = (a.progress || 0) - (b.progress || 0);
          break;
        case 'speed': {
          const sA = a.speedBytesSec || 0;
          const sB = b.speedBytesSec || 0;
          const diff = Math.abs(sA - sB);
          const maxS = Math.max(sA, sB, 1);
          // Hysteresis threshold: if speeds are within 150KB/s & 15%, preserve stable order by creation time to prevent card jitter
          if (diff < 150 * 1024 && diff / maxS < 0.15) {
            const tA = new Date(a.createdAt || 0).getTime();
            const tB = new Date(b.createdAt || 0).getTime();
            cmp = tA - tB;
          } else {
            cmp = sA - sB;
          }
          break;
        }
        case 'size':
          cmp = (a.totalBytes || 0) - (b.totalBytes || 0);
          break;
        case 'title':
          cmp = a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' });
          if (cmp === 0) {
            cmp = a.episode.localeCompare(b.episode, undefined, { numeric: true, sensitivity: 'base' });
          }
          break;
        case 'createdAt':
        default: {
          const tA = new Date(a.createdAt || 0).getTime();
          const tB = new Date(b.createdAt || 0).getTime();
          cmp = tA - tB;
          break;
        }
      }
      return sortOrder === 'desc' ? -cmp : cmp;
    });
    return list;
  }, [filteredTasks, sortBy, sortOrder]);

  // Derived grouped series from filtered tasks, with group-level sorting
  const groupedSeries = useMemo<GroupedSeries[]>(() => {
    const map = new Map<string, DownloadTask[]>();
    for (const task of filteredTasks) {
      const list = map.get(task.title) || [];
      list.push(task);
      map.set(task.title, list);
    }

    const result: GroupedSeries[] = [];
    const isMergeTask = (t: DownloadTask) => t.sourceName === '本地合并' || t.episode.startsWith('【全集合并】');

    for (const [title, groupTasks] of map.entries()) {
      // Put regular episodes first sorted naturally, and full-series merge tasks at the end
      const normalEpisodes = groupTasks
        .filter((t) => !isMergeTask(t))
        .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
      const mergeTasks = groupTasks
        .filter((t) => isMergeTask(t))
        .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
      const sorted = [...normalEpisodes, ...mergeTasks];

      // Exclude full-series merge tasks from episode count calculations to prevent inflating stats (e.g. 10 eps becoming 11)
      const statsPool = normalEpisodes.length > 0 ? normalEpisodes : sorted;

      let completed = 0;
      let active = 0;
      let failed = 0;
      let paused = 0;
      let bytes = 0;
      let dlSegs = 0;
      let totSegs = 0;
      let speed = 0;
      let progressSum = 0;
      let latestTime = 0;
      const sourcesSet = new Set<string>();

      for (const t of statsPool) {
        if (t.status === 'completed') completed++;
        else if (t.status === 'downloading' || t.status === 'merging') active++;
        else if (t.status === 'failed') failed++;
        else if (t.status === 'paused') paused++;

        bytes += t.totalBytes || 0;
        dlSegs += t.downloadedSegments || 0;
        totSegs += t.totalSegments || 0;
        if (t.status === 'downloading') {
          speed += t.speedBytesSec || 0;
        }
        progressSum += t.progress || 0;
        const taskTime = new Date(t.createdAt || 0).getTime();
        if (taskTime > latestTime) latestTime = taskTime;
        if (t.sourceName) sourcesSet.add(t.sourceName);
      }

      for (const t of mergeTasks) {
        const taskTime = new Date(t.createdAt || 0).getTime();
        if (taskTime > latestTime) latestTime = taskTime;
        if (t.status === 'merging') {
          active++;
        }
      }

      result.push({
        title,
        tasks: sorted,
        totalEpisodes: statsPool.length,
        completedCount: completed,
        activeCount: active,
        failedCount: failed,
        pausedCount: paused,
        totalBytes: bytes,
        downloadedSegments: dlSegs,
        totalSegments: totSegs,
        speedBytesSec: speed,
        avgProgress: statsPool.length > 0 ? progressSum / statsPool.length : 0,
        isAllCompleted: completed === statsPool.length && statsPool.length > 0,
        sourceNames: Array.from(sourcesSet),
        latestCreatedAt: latestTime,
      });
    }

    // Sort series groups according to selected sortBy and sortOrder
    result.sort((a, b) => {
      let cmp = 0;
      switch (sortBy) {
        case 'progress':
          cmp = a.avgProgress - b.avgProgress;
          break;
        case 'speed': {
          const sA = a.speedBytesSec;
          const sB = b.speedBytesSec;
          const diff = Math.abs(sA - sB);
          const maxS = Math.max(sA, sB, 1);
          if (diff < 200 * 1024 && diff / maxS < 0.15) {
            cmp = a.latestCreatedAt - b.latestCreatedAt;
          } else {
            cmp = sA - sB;
          }
          break;
        }
        case 'size':
          cmp = a.totalBytes - b.totalBytes;
          break;
        case 'title':
          cmp = a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' });
          break;
        case 'createdAt':
        default:
          cmp = a.latestCreatedAt - b.latestCreatedAt;
          break;
      }
      return sortOrder === 'desc' ? -cmp : cmp;
    });

    return result;
  }, [filteredTasks, sortBy, sortOrder]);

  const toggleExpandSeries = (title: string) => {
    setExpandedSeries((prev) => {
      const next = new Set(prev);
      if (next.has(title)) next.delete(title);
      else next.add(title);
      return next;
    });
  };

  const handleExpandAll = () => {
    setExpandedSeries(new Set(groupedSeries.map((g) => g.title)));
  };

  const handleCollapseAll = () => {
    setExpandedSeries(new Set());
  };

  const toggleSelectSeries = (seriesTasks: DownloadTask[]) => {
    setSelectedTaskIds((prev) => {
      const next = new Set(prev);
      const allSelected = seriesTasks.length > 0 && seriesTasks.every((t) => next.has(t.id));
      if (allSelected) {
        seriesTasks.forEach((t) => next.delete(t.id));
      } else {
        seriesTasks.forEach((t) => next.add(t.id));
      }
      return next;
    });
  };

  const handlePauseSeries = async (seriesTasks: DownloadTask[]) => {
    const activeIds = seriesTasks
      .filter((t) => t.status === 'downloading' || t.status === 'merging')
      .map((t) => t.id);
    if (activeIds.length === 0) return;
    try {
      const res = await api.batchActionTasks('pause', activeIds);
      fetchTasks();
      info(`已暂停「${seriesTasks[0]?.title}」的 ${res.affected} 个下载任务`);
    } catch (err: any) {
      error(`暂停失败: ${err.message || err}`);
    }
  };

  const handleResumeSeries = async (seriesTasks: DownloadTask[]) => {
    const nonCompletedIds = seriesTasks
      .filter((t) => t.status !== 'completed' && t.sourceName !== '本地合并' && !t.episode.includes('合并'))
      .map((t) => t.id);
    if (nonCompletedIds.length === 0) return;
    try {
      const res = await api.batchActionTasks('resume', nonCompletedIds);
      fetchTasks();
      success(`已恢复「${seriesTasks[0]?.title}」的 ${res.affected} 个任务调度`);
    } catch (err: any) {
      error(`恢复失败: ${err.message || err}`);
    }
  };

  const handleRetrySeriesFailed = async (seriesTasks: DownloadTask[]) => {
    const failedIds = seriesTasks
      .filter((t) => t.status === 'failed' && t.sourceName !== '本地合并' && !t.episode.includes('合并'))
      .map((t) => t.id);
    if (failedIds.length === 0) return;
    try {
      const res = await api.batchActionTasks('retry', failedIds);
      fetchTasks();
      info(`已将「${seriesTasks[0]?.title}」的 ${res.affected} 个失败分集重新加入调度队列`);
    } catch (err: any) {
      error(`重试失败分集出错: ${err.message || err}`);
    }
  };

  const handlePlaySeries = (seriesTasks: DownloadTask[]) => {
    const completed = seriesTasks
      .filter((t) => t.status === 'completed')
      .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    if (completed.length === 0) {
      info('该剧集暂无下载完成的分集');
      return;
    }
    handlePlayTask(completed[0]);
  };

  // Pagination calculation based on current view mode and server-side paging state
  const isGrouped = viewMode === 'grouped';
  const totalItems = isServerPaged
    ? (totalServerTasks ?? 0)
    : isGrouped
    ? groupedSeries.length
    : filteredTasks.length;
  const totalPages = Math.max(1, Math.ceil(totalItems / pageSize));
  const currentSafePage = Math.min(currentPage, totalPages);

  useEffect(() => {
    if (currentPage > totalPages) {
      setCurrentPage(totalPages);
    }
  }, [currentPage, totalPages]);

  const paginatedTasks = useMemo(() => {
    if (isServerPaged) {
      return sortedTasks;
    }
    const start = (currentSafePage - 1) * pageSize;
    return sortedTasks.slice(start, start + pageSize);
  }, [sortedTasks, isServerPaged, currentSafePage, pageSize]);

  const paginatedGroups = useMemo(() => {
    if (isServerPaged) {
      return groupedSeries;
    }
    const start = (currentSafePage - 1) * pageSize;
    return groupedSeries.slice(start, start + pageSize);
  }, [groupedSeries, isServerPaged, currentSafePage, pageSize]);

  const activeCount = taskCounts.downloading ?? tasks.filter((t) => t.status === 'downloading' || t.status === 'merging').length;
  const pausedOrPendingCount = taskCounts.other ?? tasks.filter((t) => t.status === 'paused' || t.status === 'pending').length;
  const completedCount = totalServerTasks !== null && filterTab === 'completed' ? totalServerTasks : (taskCounts.completed ?? tasks.filter((t) => t.status === 'completed').length);
  const failedCount = totalServerTasks !== null && filterTab === 'failed' ? totalServerTasks : (taskCounts.failed ?? tasks.filter((t) => t.status === 'failed').length);
  const totalCount = taskCounts.all ?? tasks.length;
  const totalSpeed = useMemo(() => {
    return tasks
      .filter((t) => t.status === 'downloading' || t.status === 'merging')
      .reduce((acc, t) => acc + (t.speedBytesSec || 0), 0);
  }, [tasks]);

  if (!user) {
    return (
      <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 py-20 text-center">
        <div className="max-w-md mx-auto p-8 rounded-3xl bg-slate-900/60 border border-slate-800 shadow-2xl backdrop-blur-sm space-y-4">
          <div className="w-16 h-16 rounded-2xl bg-indigo-500/10 border border-indigo-500/20 text-indigo-400 flex items-center justify-center mx-auto">
            <Download className="w-8 h-8" />
          </div>
          <h2 className="text-xl font-bold text-white">请先登录</h2>
          <p className="text-sm text-slate-400 leading-relaxed">
            登录后即可查看与管理您的专属下载任务与已下载剧集
          </p>
          <button
            onClick={openLoginModal}
            className="w-full py-3 px-4 rounded-xl bg-indigo-600 hover:bg-indigo-500 text-white font-medium text-sm transition shadow-lg shadow-indigo-600/30"
          >
            立即登录 / 注册
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Top Header */}
      <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between pb-4 border-b border-slate-800 gap-4">
        <div>
          <div className="flex items-center space-x-2.5 flex-wrap">
            <h2 className="text-xl font-bold text-white flex items-center space-x-2">
              <Download className="h-6 w-6 text-indigo-400" />
              <span>流媒体并发下载中心</span>
            </h2>
            {activeCount > 0 && (
              <span className="flex items-center space-x-1.5 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/30">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400 animate-pulse" />
                <span>总速度: {formatSpeed(totalSpeed)}</span>
              </span>
            )}
            {maxDownloadSpeedMB > 0 ? (
              <button
                type="button"
                onClick={() => isAdmin && handleOpenSpeedModal()}
                disabled={!isAdmin}
                className={`flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-amber-500/10 text-amber-400 border border-amber-500/30 ${
                  isAdmin ? 'cursor-pointer hover:bg-amber-500/20 hover:border-amber-400/50 transition' : 'cursor-default'
                }`}
                title={isAdmin ? '点击快速调整全局下载限速' : '系统设置中已启用全局并发限速'}
              >
                <Gauge className="h-3 w-3" />
                <span>限速: {maxDownloadSpeedMB} MB/s</span>
                {isAdmin && <span className="text-[10px] text-amber-300 opacity-80 underline ml-0.5">调节</span>}
              </button>
            ) : isAdmin ? (
              <button
                type="button"
                onClick={handleOpenSpeedModal}
                className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-slate-800/80 hover:bg-slate-700/80 text-slate-300 border border-slate-700 hover:border-slate-600 transition cursor-pointer"
                title="点击快速设定全局并发限速"
              >
                <Gauge className="h-3 w-3 text-slate-400" />
                <span>不限速</span>
                <span className="text-[10px] text-indigo-400 underline ml-0.5">设置限速</span>
              </button>
            ) : null}
          </div>
          <p className="text-xs text-slate-400 mt-1">
            剧集专属文件夹自动归档 · 原生 M3U8/MP4 并发分片抓取 · FFmpeg 按序合集拼接
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {notifPermission !== 'granted' && (
            <button
              onClick={handleEnableNotifications}
              className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-amber-500/10 hover:bg-amber-500/20 text-xs text-amber-300 border border-amber-500/30 transition cursor-pointer"
              title="开启浏览器桌面通知，在挂机下载完成时自动提醒"
            >
              <Bell className="h-3.5 w-3.5" />
              <span>开启下载通知</span>
            </button>
          )}

          {/* Merge Episodes Button */}
          <button
            onClick={() => handleOpenMergeModal()}
            disabled={mergeLoading}
            className="flex items-center space-x-1.5 px-3.5 py-1.5 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-xs font-semibold text-white transition active:scale-95 shadow-md shadow-indigo-600/20 cursor-pointer disabled:opacity-50"
          >
            {mergeLoading ? <Loader2 className="h-4 w-4 animate-spin" /> : <Layers className="h-4 w-4" />}
            <span>按顺序合并剧集</span>
          </button>

          {activeCount > 0 && (
            <button
              onClick={handlePauseAll}
              className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-300 hover:text-white transition active:scale-95 cursor-pointer"
            >
              <Pause className="h-3.5 w-3.5" />
              <span>全部暂停</span>
            </button>
          )}

          <button
            onClick={handleResumeAll}
            className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white text-xs transition active:scale-95 border border-indigo-500/30 cursor-pointer"
          >
            <Play className="h-3.5 w-3.5" />
            <span>全部开始</span>
          </button>

          {failedCount > 0 && (
            <>
              <button
                onClick={handleRetryAllFailed}
                className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-rose-500/20 hover:bg-rose-500 text-rose-300 hover:text-white text-xs transition active:scale-95 border border-rose-500/40 cursor-pointer"
                title="一键将所有失败任务重新加入调度队列"
              >
                <RefreshCw className="h-3.5 w-3.5" />
                <span>重试全部失败 ({failedCount})</span>
              </button>
              <button
                onClick={handleClearFailed}
                className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-rose-500/20 hover:border-rose-500/40 text-xs text-rose-300 hover:text-rose-200 transition active:scale-95 border border-transparent cursor-pointer"
                title="一键清空所有失败任务记录并释放临时缓存"
              >
                <Trash2 className="h-3.5 w-3.5 text-rose-400" />
                <span>清理全部失败</span>
              </button>
            </>
          )}

          {completedCount > 0 && (
            <button
              onClick={handleClearCompleted}
              className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-300 hover:text-white transition active:scale-95 cursor-pointer"
              title="一键安全清空已完成记录（可保留本地视频文件）"
            >
              <CheckCheck className="h-3.5 w-3.5 text-indigo-400" />
              <span>清空已完成</span>
            </button>
          )}

          {/* Export / Import Tasks buttons */}
          <button
            onClick={handleExportTasks}
            className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-300 hover:text-white transition active:scale-95 cursor-pointer"
            title="将当前全部下载任务导出为 JSON 文件，便于备份与跨设备迁移"
          >
            <FileJson className="h-3.5 w-3.5 text-indigo-400" />
            <span>导出清单</span>
          </button>

          <button
            onClick={() => fileInputRef.current?.click()}
            className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-300 hover:text-white transition active:scale-95 cursor-pointer"
            title="从备份的 JSON 清单批量导入并恢复下载任务"
          >
            <Upload className="h-3.5 w-3.5 text-indigo-400" />
            <span>导入任务</span>
          </button>

          <input
            ref={fileInputRef}
            type="file"
            accept=".json"
            className="hidden"
            onChange={handleImportTasks}
          />

          <button
            onClick={() => fetchTasks()}
            className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-300 hover:text-white transition active:scale-95 cursor-pointer"
          >
            <RefreshCw className="h-3.5 w-3.5" />
            <span>刷新</span>
          </button>
        </div>
      </div>

      {/* Disk Space & Quota Dashboard */}
      {diskSpaceData && diskSpaceData.diskSpace && (
        <div className="bg-slate-900/90 border border-slate-800 p-3.5 rounded-2xl shadow-sm space-y-2">
          <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between gap-2 text-xs">
            <div className="flex items-center space-x-2">
              <div
                className={`p-1.5 rounded-lg ${
                  diskSpaceData.diskSpace.usagePercent >= 90
                    ? 'bg-rose-500/10 text-rose-400 border border-rose-500/30'
                    : diskSpaceData.diskSpace.usagePercent >= 75
                    ? 'bg-amber-500/10 text-amber-400 border border-amber-500/30'
                    : 'bg-indigo-500/10 text-indigo-400 border border-indigo-500/20'
                }`}
              >
                <HardDrive className="h-4 w-4" />
              </div>
              <div>
                <span className="font-semibold text-white">存储盘空间状态: </span>
                <span className="text-slate-300">
                  可用 <strong className="text-indigo-400 font-bold">{diskSpaceData.diskSpace.availableFormat}</strong> / 总容量{' '}
                  {diskSpaceData.diskSpace.totalFormat}
                </span>
                <span className="text-slate-500 ml-1.5 font-mono text-[11px]">
                  (已用 {diskSpaceData.diskSpace.usagePercent.toFixed(1)}%)
                </span>
              </div>
            </div>

            <div className="flex items-center space-x-2 text-[11px]">
              {diskSpaceData.diskSpace.usagePercent >= 90 ? (
                <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full font-semibold bg-rose-500/20 text-rose-300 border border-rose-500/40 animate-pulse">
                  <AlertTriangle className="h-3 w-3" />
                  <span>磁盘容量严重紧缺</span>
                </span>
              ) : diskSpaceData.diskSpace.usagePercent >= 75 ? (
                <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full font-semibold bg-amber-500/20 text-amber-300 border border-amber-500/30">
                  <AlertTriangle className="h-3 w-3" />
                  <span>磁盘使用率偏高</span>
                </span>
              ) : (
                <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
                  <CheckCircle2 className="h-3 w-3" />
                  <span>存储空间充足</span>
                </span>
              )}
              {diskSpaceData.minFreeDiskGB && diskSpaceData.minFreeDiskGB > 0 ? (
                <span
                  className="text-slate-500 text-[10px]"
                  title="当剩余空间低于此阈值时，系统将暂停接纳新任务以保护宿主机系统"
                >
                  安全底线: {diskSpaceData.minFreeDiskGB} GB
                </span>
              ) : null}
            </div>
          </div>

          {/* Usage Progress Bar */}
          <div className="h-1.5 w-full bg-slate-950 rounded-full overflow-hidden">
            <div
              className={`h-full rounded-full transition-all duration-500 ${
                diskSpaceData.diskSpace.usagePercent >= 90
                  ? 'bg-gradient-to-r from-amber-500 to-rose-500'
                  : diskSpaceData.diskSpace.usagePercent >= 75
                  ? 'bg-gradient-to-r from-amber-500 to-orange-500'
                  : 'bg-gradient-to-r from-indigo-500 via-indigo-400 to-emerald-400'
              }`}
              style={{ width: `${Math.min(100, diskSpaceData.diskSpace.usagePercent)}%` }}
            />
          </div>
        </div>
      )}

      {/* Filter and Search Bar */}
      <div className="bg-slate-900 border border-slate-800 p-3.5 rounded-2xl flex flex-col md:flex-row items-stretch md:items-center justify-between gap-3 text-xs">
        {/* Status Tabs */}
        <div className="flex items-center space-x-1.5 overflow-x-auto pb-1 md:pb-0">
          <button
            onClick={() => {
              setFilterTab('all');
              setCurrentPage(1);
            }}
            className={`px-3 py-1.5 rounded-lg font-medium transition ${
              filterTab === 'all'
                ? 'bg-indigo-600 text-white shadow-sm'
                : 'text-slate-400 hover:text-white bg-slate-950'
            }`}
          >
            全部任务 ({totalCount})
          </button>

          <button
            onClick={() => {
              setFilterTab('downloading');
              setCurrentPage(1);
            }}
            className={`px-3 py-1.5 rounded-lg font-medium transition ${
              filterTab === 'downloading'
                ? 'bg-emerald-600 text-white shadow-sm'
                : 'text-slate-400 hover:text-white bg-slate-950'
            }`}
          >
            下载中 ({activeCount})
          </button>

          <button
            onClick={() => {
              setFilterTab('completed');
              setCurrentPage(1);
            }}
            className={`px-3 py-1.5 rounded-lg font-medium transition ${
              filterTab === 'completed'
                ? 'bg-indigo-600 text-white shadow-sm'
                : 'text-slate-400 hover:text-white bg-slate-950'
            }`}
          >
            已完成 ({completedCount})
          </button>

          <button
            onClick={() => {
              setFilterTab('failed');
              setCurrentPage(1);
            }}
            className={`px-3 py-1.5 rounded-lg font-medium transition ${
              filterTab === 'failed'
                ? 'bg-rose-600 text-white shadow-sm'
                : failedCount > 0
                ? 'text-rose-400 hover:text-rose-300 bg-slate-950 border border-rose-500/30'
                : 'text-slate-400 hover:text-white bg-slate-950'
            }`}
          >
            失败 ({failedCount})
          </button>

          <button
            onClick={() => {
              setFilterTab('other');
              setCurrentPage(1);
            }}
            className={`px-3 py-1.5 rounded-lg font-medium transition ${
              filterTab === 'other'
                ? 'bg-indigo-600 text-white shadow-sm'
                : 'text-slate-400 hover:text-white bg-slate-950'
            }`}
          >
            暂停 / 等待 ({pausedOrPendingCount})
          </button>
        </div>

        {/* View Mode & Page Size & Search */}
        <div className="flex flex-wrap items-center gap-2">
          {/* View mode toggle */}
          <div className="flex items-center p-0.5 rounded-xl bg-slate-950 border border-slate-800">
            <button
              onClick={() => {
                setViewMode('grouped');
                try {
                  localStorage.setItem('zy_downloads_view_mode', 'grouped');
                } catch (_) {}
                setCurrentPage(1);
              }}
              className={`flex items-center space-x-1 px-2.5 py-1 rounded-lg text-xs font-medium transition cursor-pointer ${
                isGrouped
                  ? 'bg-indigo-600 text-white shadow-sm'
                  : 'text-slate-400 hover:text-white'
              }`}
              title="按剧集聚合展示折叠卡片，统计整剧进度"
            >
              <LayoutList className="h-3.5 w-3.5" />
              <span>剧集聚合</span>
            </button>
            <button
              onClick={() => {
                setViewMode('flat');
                try {
                  localStorage.setItem('zy_downloads_view_mode', 'flat');
                } catch (_) {}
                setCurrentPage(1);
              }}
              className={`flex items-center space-x-1 px-2.5 py-1 rounded-lg text-xs font-medium transition ${
                !isGrouped
                  ? 'bg-indigo-600 text-white shadow-sm'
                  : 'text-slate-400 hover:text-white'
              }`}
              title="平铺展示每一集分片下载详情"
            >
              <List className="h-3.5 w-3.5" />
              <span>平铺列表</span>
            </button>
          </div>

          {isGrouped && groupedSeries.length > 0 && (
            <div className="hidden sm:flex items-center space-x-1 text-xs text-slate-400">
              <button
                onClick={handleExpandAll}
                className="px-2 py-1 rounded-lg hover:text-white hover:bg-slate-800 transition"
              >
                展开全部
              </button>
              <span className="text-slate-700">|</span>
              <button
                onClick={handleCollapseAll}
                className="px-2 py-1 rounded-lg hover:text-white hover:bg-slate-800 transition"
              >
                收起全部
              </button>
            </div>
          )}

          <div className="relative w-full sm:w-52">
            <Search className="absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-500" />
            <input
              type="text"
              value={searchText}
              onChange={(e) => {
                setSearchText(e.target.value);
                setCurrentPage(1);
              }}
              placeholder="搜索任务名称/剧集..."
              className="w-full bg-slate-950 border border-slate-700/80 rounded-xl pl-8 pr-7 py-1 text-xs text-slate-200 placeholder-slate-500 focus:outline-none focus:border-indigo-500"
            />
            {searchText && (
              <button
                type="button"
                onClick={() => {
                  setSearchText('');
                  setCurrentPage(1);
                }}
                className="absolute right-2 top-1.5 p-0.5 text-slate-400 hover:text-white rounded transition"
                title="清空搜索"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>

          <select
            value={pageSize}
            onChange={(e) => {
              setPageSize(Number(e.target.value));
              setCurrentPage(1);
            }}
            className="bg-slate-950 border border-slate-800 rounded-xl px-2.5 py-1 text-slate-300 text-xs focus:outline-none cursor-pointer"
          >
            {[10, 20, 30, 50].map((s) => (
              <option key={s} value={s}>
                {s}{isGrouped ? '剧/页' : '条/页'}
              </option>
            ))}
          </select>

          {/* Multi-Dimensional Sort Controls */}
          <div className="flex items-center space-x-1 bg-slate-950 border border-slate-800 rounded-xl px-1.5 py-0.5">
            <span className="text-[11px] text-slate-500 pl-1">排序:</span>
            <select
              value={sortBy}
              onChange={(e) => {
                const val = e.target.value as SortByField;
                setSortBy(val);
                try {
                  localStorage.setItem('zy_downloads_sort_by', val);
                } catch (_) {}
              }}
              className="bg-transparent text-slate-300 text-xs focus:outline-none cursor-pointer py-1"
              title="选择排序维度"
            >
              <option value="createdAt" className="bg-slate-900 text-slate-200">按创建时间</option>
              <option value="progress" className="bg-slate-900 text-slate-200">按下载进度</option>
              <option value="speed" className="bg-slate-900 text-slate-200">按实时速度</option>
              <option value="size" className="bg-slate-900 text-slate-200">按文件大小</option>
              <option value="title" className="bg-slate-900 text-slate-200">按剧目名称</option>
            </select>

            <button
              onClick={() => {
                const nextOrder = sortOrder === 'desc' ? 'asc' : 'desc';
                setSortOrder(nextOrder);
                try {
                  localStorage.setItem('zy_downloads_sort_order', nextOrder);
                } catch (_) {}
              }}
              className="p-1 rounded-lg text-slate-400 hover:text-white hover:bg-slate-800 transition flex items-center justify-center cursor-pointer"
              title={sortOrder === 'desc' ? '当前：倒序/从大到小（点击切换为正序）' : '当前：正序/从小到大（点击切换为倒序）'}
            >
              {sortOrder === 'desc' ? (
                <ArrowDown className="h-3.5 w-3.5 text-indigo-400" />
              ) : (
                <ArrowUp className="h-3.5 w-3.5 text-indigo-400" />
              )}
            </button>
          </div>
        </div>
      </div>

      {/* Batch Action Toolbar when items selected */}
      {selectedTaskIds.size > 0 && (
        <div className="bg-indigo-950/40 border border-indigo-500/30 rounded-2xl p-3 flex flex-wrap items-center justify-between gap-3 text-xs shadow-md">
          <div className="flex items-center space-x-2 text-indigo-300 font-medium">
            <CheckSquare className="h-4 w-4 text-indigo-400" />
            <span>已选中 {selectedTaskIds.size} 个任务</span>
            <button
              onClick={() => {
                const currentPageTaskIds = isGrouped
                  ? paginatedGroups.flatMap((g) => g.tasks.map((t) => t.id))
                  : paginatedTasks.map((t) => t.id);
                const allPageSelected =
                  currentPageTaskIds.length > 0 &&
                  currentPageTaskIds.every((id) => selectedTaskIds.has(id));

                if (allPageSelected) {
                  setSelectedTaskIds((prev) => {
                    const next = new Set(prev);
                    currentPageTaskIds.forEach((id) => next.delete(id));
                    return next;
                  });
                } else {
                  setSelectedTaskIds((prev) => {
                    const next = new Set(prev);
                    currentPageTaskIds.forEach((id) => next.add(id));
                    return next;
                  });
                }
              }}
              className="ml-2 text-xs text-indigo-400 hover:text-indigo-200 underline cursor-pointer"
            >
              {(isGrouped
                ? paginatedGroups.flatMap((g) => g.tasks.map((t) => t.id))
                : paginatedTasks.map((t) => t.id)
              ).every((id) => selectedTaskIds.has(id))
                ? '取消本页'
                : '全选本页'}
            </button>
            {filteredTasks.length > (isGrouped ? paginatedGroups.flatMap((g) => g.tasks.map((t) => t.id)).length : paginatedTasks.length) && (
              <button
                onClick={() => {
                  const allIds = filteredTasks.map((t) => t.id);
                  const isAllSelected = allIds.every((id) => selectedTaskIds.has(id));
                  if (isAllSelected) {
                    setSelectedTaskIds(new Set());
                  } else {
                    setSelectedTaskIds(new Set(allIds));
                    info(`已选中全部 ${allIds.length} 个跨页任务`);
                  }
                }}
                className="ml-1.5 text-xs text-indigo-400 hover:text-indigo-200 underline cursor-pointer"
              >
                {filteredTasks.every((t) => selectedTaskIds.has(t.id))
                  ? '取消全部'
                  : `全选所有 (${filteredTasks.length}项)`}
              </button>
            )}
            <button
              onClick={() => {
                const currentPageTaskIds = isGrouped
                  ? paginatedGroups.flatMap((g) => g.tasks.map((t) => t.id))
                  : paginatedTasks.map((t) => t.id);
                setSelectedTaskIds((prev) => {
                  const next = new Set(prev);
                  currentPageTaskIds.forEach((id) => {
                    if (next.has(id)) next.delete(id);
                    else next.add(id);
                  });
                  return next;
                });
              }}
              className="ml-1.5 text-xs text-indigo-400 hover:text-indigo-200 underline cursor-pointer"
            >
              反选
            </button>
            <button
              onClick={() => {
                const failedIds = tasks.filter((t) => t.status === 'failed').map((t) => t.id);
                if (failedIds.length === 0) {
                  info('当前暂无下载失败的任务');
                  return;
                }
                setSelectedTaskIds(new Set(failedIds));
                info(`已全选 ${failedIds.length} 个失败任务，可直接点击批量重试`);
              }}
              className="ml-1.5 text-xs text-amber-400 hover:text-amber-300 underline cursor-pointer"
            >
              选失败项
            </button>
            <button
              onClick={() => setSelectedTaskIds(new Set())}
              className="ml-1.5 text-xs text-slate-400 hover:text-rose-400 underline cursor-pointer"
            >
              清空选择
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button
              onClick={handleBatchPauseSelected}
              className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-200 transition"
            >
              <Pause className="h-3.5 w-3.5" />
              <span>批量暂停</span>
            </button>
            <button
              onClick={handleBatchResumeSelected}
              className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-indigo-600 hover:bg-indigo-500 text-white transition shadow-sm"
            >
              <Play className="h-3.5 w-3.5" />
              <span>批量开始</span>
            </button>
            <button
              onClick={handleBatchRetrySelected}
              className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-amber-600/30 hover:bg-amber-600 text-amber-300 hover:text-white border border-amber-500/30 transition"
            >
              <RefreshCw className="h-3.5 w-3.5" />
              <span>批量重试</span>
            </button>
            <button
              onClick={handleBatchCopyUrls}
              className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-indigo-300 hover:text-white border border-indigo-500/20 transition cursor-pointer"
              title="复制所选分集的播放与下载直链至剪贴板"
            >
              <Copy className="h-3.5 w-3.5" />
              <span>复制链接</span>
            </button>
            <button
              onClick={handleBatchDeleteSelected}
              className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-rose-600/30 hover:bg-rose-600 text-rose-300 hover:text-white border border-rose-500/30 transition cursor-pointer"
            >
              <Trash2 className="h-3.5 w-3.5" />
              <span>批量删除</span>
            </button>
            <button
              onClick={() => setSelectedTaskIds(new Set())}
              className="px-2.5 py-1.5 rounded-xl text-slate-400 hover:text-slate-200 transition"
            >
              清空勾选
            </button>
          </div>
        </div>
      )}

      {/* Task List */}
      {loading ? (
        <div className="py-20 text-center text-sm text-slate-500">正在获取下载任务列表...</div>
      ) : totalItems === 0 ? (
        <div className="py-24 text-center space-y-3 bg-slate-900/40 border border-slate-800/60 rounded-3xl">
          <Download className="h-12 w-12 text-slate-700 mx-auto" />
          <h3 className="text-base font-medium text-slate-300">当前分类暂无下载任务</h3>
          <p className="text-xs text-slate-500 max-w-sm mx-auto">
            在影视搜索页面搜索喜爱的剧目或电影，点击 “下载” 即可批量加入下载队列。
          </p>
        </div>
      ) : isGrouped ? (
        <div className="space-y-4">
          {paginatedGroups.map((group) => (
            <SeriesAccordionCard
              key={group.title}
              group={group}
              isExpanded={expandedSeries.has(group.title)}
              selectedTaskIds={selectedTaskIds}
              onToggleExpand={toggleExpandSeries}
              onToggleSelectSeries={toggleSelectSeries}
              onToggleSelectTask={toggleSelectTask}
              onPlaySeries={handlePlaySeries}
              onOpenMergeModal={() => handleOpenMergeModal(group.title)}
              onPauseSeries={handlePauseSeries}
              onResumeSeries={handleResumeSeries}
              onRetrySeriesFailed={handleRetrySeriesFailed}
              onPlayTask={handlePlayTask}
              onPauseTask={handlePause}
              onResumeTask={handleResume}
              onRetryTask={handleRetry}
              onSwitchSource={(t) => setSwitchingTask(t)}
              onTopTask={handleTop}
              onDeleteTask={(task) => setDeletingTasks([task])}
              onOpenFolder={handleOpenFolder}
              onCopyPath={handleCopyPath}
              onCopyUrl={handleCopyUrl}
              calculateETA={calculateETA}
              getVideoStreamUrl={getVideoStreamUrl}
              formatBytes={formatBytes}
              formatSpeed={formatSpeed}
              getStatusBadge={getStatusBadge}
            />
          ))}
        </div>
      ) : (
        <div className="space-y-3">
          {paginatedTasks.map((task) => {
            const isCompleted = task.status === 'completed';
            const isDownloading = task.status === 'downloading';
            const eta = calculateETA(task);
            const streamUrl = getVideoStreamUrl(task);
            const fileName = task.filePath.split(/[\\/]/).pop() || '';

            return (
              <div
                key={task.id}
                className="bg-slate-900 border border-slate-800 rounded-2xl p-5 hover:border-slate-700 transition space-y-4 shadow-lg shadow-black/20"
              >
                {/* Title & Status */}
                <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
                  <div className="space-y-1">
                    <div className="flex items-center space-x-2">
                      <button
                        onClick={() => toggleSelectTask(task.id)}
                        className="p-1 -ml-1 text-slate-500 hover:text-indigo-400 transition shrink-0"
                        title={selectedTaskIds.has(task.id) ? '取消勾选' : '勾选任务'}
                      >
                        {selectedTaskIds.has(task.id) ? (
                          <CheckSquare className="h-4 w-4 text-indigo-400" />
                        ) : (
                          <Square className="h-4 w-4 text-slate-600 hover:text-slate-400" />
                        )}
                      </button>
                      <span className="font-bold text-base text-white">{task.title}</span>
                      <span className="text-xs px-2 py-0.5 rounded-md bg-indigo-500/20 text-indigo-300 font-medium">
                        {task.episode}
                      </span>
                      {getStatusBadge(task.status)}
                      {isAdmin && task.username && (
                        <span className="text-xs px-2 py-0.5 rounded-md bg-slate-800 text-slate-300 border border-slate-700/60 font-mono">
                          用户: {task.username}
                        </span>
                      )}
                    </div>
                    <div className="text-xs text-slate-400 flex flex-wrap items-center gap-2.5">
                      <span>来源: {task.sourceName}</span>
                      <span>•</span>
                      <span className="flex items-center space-x-1 text-slate-400 font-mono">
                        <Folder className="h-3.5 w-3.5 text-indigo-400 shrink-0" />
                        <span className="truncate max-w-sm" title={task.filePath}>
                          {task.relativePath || task.filePath}
                        </span>
                      </span>
                    </div>
                  </div>

                  {/* Actions */}
                  <div className="flex items-center space-x-2 self-end sm:self-center">
                    {isCompleted ? (
                      <div className="flex items-center space-x-2">
                        <button
                          onClick={() => handlePlayTask(task)}
                          className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-xs font-semibold text-white transition shadow-sm cursor-pointer"
                          title="在内置高清播放器中播放（支持空格、快进、倍速等键盘快捷键）"
                        >
                          <Play className="h-3.5 w-3.5 fill-white" />
                          <span>播放</span>
                        </button>
                        <a
                          href={getVideoStreamUrl(task, true)}
                          download={fileName}
                          className="flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs font-medium text-slate-200 transition"
                          title="直接保存/下载到本地设备"
                        >
                          <Download className="h-3.5 w-3.5" />
                          <span>保存</span>
                        </a>
                        {task.filePath && (
                          <button
                            type="button"
                            onClick={() => handleCopyPath(task.filePath)}
                            className="p-1.5 rounded-xl text-slate-400 hover:text-indigo-300 hover:bg-slate-800 transition cursor-pointer"
                            title={`复制本地物理绝对路径: ${task.filePath}`}
                          >
                            <Copy className="h-3.5 w-3.5" />
                          </button>
                        )}
                        {task.filePath && (
                          <button
                            type="button"
                            onClick={() => handleOpenFolder(task.id)}
                            className="p-1.5 rounded-xl text-slate-400 hover:text-emerald-400 hover:bg-slate-800 transition cursor-pointer"
                            title="在系统文件管理器中定位选中该文件"
                          >
                            <Folder className="h-3.5 w-3.5" />
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => handleCopyStreamUrl(task)}
                          className="p-1.5 rounded-xl text-slate-400 hover:text-emerald-400 hover:bg-slate-800 transition cursor-pointer"
                          title="复制局域网串流播放地址 (支持直接粘贴至 PotPlayer / VLC / Infuse 播放)"
                        >
                          <Tv className="h-3.5 w-3.5" />
                        </button>
                        <a
                          href={streamUrl}
                          target="_blank"
                          rel="noreferrer"
                          className="p-1.5 rounded-lg text-slate-400 hover:text-slate-200 hover:bg-slate-800 transition"
                          title="在新标签页使用浏览器原生播放器打开"
                        >
                          <ExternalLink className="h-3.5 w-3.5" />
                        </a>
                      </div>
                    ) : isDownloading ? (
                      <button
                        onClick={() => handlePause(task.id)}
                        className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-200 transition"
                      >
                        <Pause className="h-3.5 w-3.5" />
                        <span>暂停</span>
                      </button>
                    ) : task.status === 'failed' ? (
                      <div className="flex items-center space-x-1.5">
                        <button
                          onClick={() => handleRetry(task.id)}
                          className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-amber-600/20 hover:bg-amber-600 text-amber-300 hover:text-white border border-amber-500/30 text-xs transition cursor-pointer"
                          title="重新加入下载调度队列并续传分片"
                        >
                          <RefreshCw className="h-3.5 w-3.5" />
                          <span>重试</span>
                        </button>
                        <button
                          onClick={() => setSwitchingTask(task)}
                          className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-indigo-600/20 hover:bg-indigo-600 text-indigo-300 hover:text-white border border-indigo-500/30 text-xs transition cursor-pointer"
                          title="原线路失效，一键切换至其他可用采集源重新下载"
                        >
                          <Sparkles className="h-3.5 w-3.5 text-indigo-300" />
                          <span>换源重试</span>
                        </button>
                      </div>
                    ) : (
                      <button
                        onClick={() => handleResume(task.id)}
                        className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white text-xs transition"
                      >
                        <Play className="h-3.5 w-3.5" />
                        <span>继续</span>
                      </button>
                    )}

                    {task.status !== 'completed' && task.status !== 'merging' && (
                      <button
                        onClick={() => handleTop(task.id)}
                        className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-slate-800/80 hover:bg-slate-700 text-xs text-slate-300 hover:text-indigo-300 transition"
                        title="置顶该任务，优先调度下载"
                      >
                        <ArrowUp className="h-3.5 w-3.5" />
                        <span>置顶</span>
                      </button>
                    )}

                    {task.sourceUrl && (
                      <button
                        type="button"
                        onClick={() => handleCopyUrl(task.sourceUrl)}
                        className="hidden sm:inline-flex p-2 rounded-xl text-slate-400 hover:text-indigo-300 hover:bg-slate-800 transition cursor-pointer"
                        title="复制原始视频流地址 (M3U8/MP4)"
                      >
                        <Link2 className="h-4 w-4" />
                      </button>
                    )}

                    <button
                      onClick={() => setDeletingTasks([task])}
                      className="p-2 rounded-xl text-slate-400 hover:text-rose-400 hover:bg-rose-500/10 transition"
                      title="删除任务"
                    >
                      <Trash2 className="h-4 w-4" />
                    </button>
                  </div>
                </div>

                {/* Progress Bar */}
                <div className="space-y-1.5">
                  <div className="w-full bg-slate-950 rounded-full h-2.5 overflow-hidden border border-slate-800">
                    <div
                      className={`h-full transition-all duration-300 rounded-full ${
                        isCompleted
                          ? 'bg-indigo-500'
                          : task.status === 'failed'
                          ? 'bg-rose-500'
                          : 'bg-gradient-to-r from-indigo-500 to-emerald-400'
                      }`}
                      style={{ width: `${Math.min(100, Math.max(0, task.progress))}%` }}
                    />
                  </div>

                  {/* Progress Stats */}
                  <div className="flex items-center justify-between text-xs text-slate-400 font-mono">
                    <div className="flex items-center space-x-3">
                      <span>{task.progress.toFixed(1)}%</span>
                      {task.totalSegments > 0 && (
                        <span>
                          分片: {task.downloadedSegments} / {task.totalSegments}
                        </span>
                      )}
                      {task.totalBytes > 0 && <span>大小: {formatBytes(task.totalBytes)}</span>}
                      {eta && (
                        <span className="text-indigo-400 flex items-center space-x-1">
                          <Clock className="h-3 w-3" />
                          <span>{eta}</span>
                        </span>
                      )}
                    </div>

                    <div className="font-semibold text-emerald-400">
                      {isDownloading ? formatSpeed(task.speedBytesSec) : ''}
                    </div>
                  </div>
                </div>

                {/* Error Banner */}
                {task.errorMsg && (
                  <div className="text-xs text-rose-400 bg-rose-500/10 border border-rose-500/20 p-2.5 rounded-xl">
                    错误详情: {task.errorMsg}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      {/* Pagination Controls */}
      {totalPages > 1 && (
        <div className="flex items-center justify-center space-x-2 pt-4 pb-2">
          <button
            disabled={currentSafePage <= 1}
            onClick={() => {
              setCurrentPage((p) => Math.max(1, Math.min(p, totalPages) - 1));
              window.scrollTo({ top: 0, behavior: 'smooth' });
            }}
            className={`flex items-center space-x-1 px-3 py-1.5 rounded-xl border text-xs font-medium transition ${
              currentSafePage <= 1
                ? 'bg-slate-900 border-slate-800 text-slate-600 cursor-not-allowed'
                : 'bg-slate-900 border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white'
            }`}
          >
            <ChevronLeft className="h-3.5 w-3.5" />
            <span>上一页</span>
          </button>

          <div className="flex items-center space-x-1">
            {(() => {
              const pageWindowStart = Math.max(1, Math.min(currentSafePage - 2, totalPages - 4));
              return Array.from({ length: Math.min(5, totalPages) }).map((_, i) => {
                const p = pageWindowStart + i;
                const isActive = p === currentSafePage;
                return (
                  <button
                    key={p}
                    onClick={() => {
                      setCurrentPage(p);
                      window.scrollTo({ top: 0, behavior: 'smooth' });
                    }}
                    className={`h-8 w-8 rounded-xl text-xs font-medium transition ${
                      isActive
                        ? 'bg-indigo-600 text-white font-bold shadow-md shadow-indigo-600/30'
                        : 'bg-slate-900 border border-slate-800 text-slate-400 hover:bg-slate-800 hover:text-white'
                    }`}
                  >
                    {p}
                  </button>
                );
              });
            })()}
          </div>

          <button
            disabled={currentSafePage >= totalPages}
            onClick={() => {
              setCurrentPage((p) => Math.min(totalPages, Math.max(1, p) + 1));
              window.scrollTo({ top: 0, behavior: 'smooth' });
            }}
            className={`flex items-center space-x-1 px-3 py-1.5 rounded-xl border text-xs font-medium transition ${
              currentSafePage >= totalPages
                ? 'bg-slate-900 border-slate-800 text-slate-600 cursor-not-allowed'
                : 'bg-slate-900 border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white'
            }`}
          >
            <span>下一页</span>
            <ChevronRight className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {/* Merge Episodes Modal */}
      {showMergeModal && (
        <React.Suspense fallback={null}>
          <MergeEpisodesModal
            completedTasks={mergeCompletedTasks}
            initialTitle={mergeInitialTitle}
            onClose={() => setShowMergeModal(false)}
            onSuccess={() => fetchTasks()}
          />
        </React.Suspense>
      )}

      {/* Switch Source / Self-healing Modal */}
      {switchingTask && (
        <React.Suspense fallback={null}>
          <SwitchSourceModal
            task={switchingTask}
            onClose={() => setSwitchingTask(null)}
            onSuccess={() => fetchTasks()}
          />
        </React.Suspense>
      )}

      {/* Delete Confirmation Modal */}
      {deletingTasks && (
        <div
          onClick={(e) => {
            if (e.target === e.currentTarget && !deleteOperating) {
              setDeletingTasks(null);
            }
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
        >
          <div className="relative w-full max-w-lg bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl p-6 ring-1 ring-rose-500/30 shadow-[0_12px_45px_-10px_rgba(244,63,94,0.3)] space-y-5 scale-100 animate-in zoom-in-95 duration-200">
            <div className="flex items-start justify-between pb-1">
              <div className="flex items-center space-x-3">
                <div className="w-10 h-10 rounded-xl bg-rose-500/15 border border-rose-500/30 text-rose-400 shadow-sm shadow-rose-500/20 flex items-center justify-center shrink-0">
                  <Trash2 className="w-5 h-5" />
                </div>
                <div>
                  <h3 className="text-base font-bold text-white tracking-wide">
                    {deletingTasks.every((t) => t.status === 'completed')
                      ? '安全清理已完成任务记录'
                      : '删除下载任务'}
                  </h3>
                  <p className="text-xs text-slate-400 mt-0.5">
                    {deletingTasks.length === 1
                      ? `${deletingTasks[0].title} · ${deletingTasks[0].episode}`
                      : `已选择 ${deletingTasks.length} 个任务`}
                  </p>
                </div>
              </div>
              <button
                onClick={() => setDeletingTasks(null)}
                disabled={deleteOperating}
                className="p-1.5 rounded-xl text-slate-400 hover:text-white hover:bg-slate-800/80 transition active:scale-95 cursor-pointer disabled:opacity-50"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {deletingTasks.length > 1 && (
              <div className="max-h-36 overflow-y-auto space-y-1.5 p-3 rounded-xl bg-slate-950/70 border border-slate-800/80 text-xs text-slate-300">
                {deletingTasks.map((t) => (
                  <div key={t.id} className="flex items-center justify-between text-slate-300">
                    <span className="truncate pr-2">{t.title} - {t.episode}</span>
                    <span className="text-[10px] text-slate-500 shrink-0 font-mono">{t.status}</span>
                  </div>
                ))}
              </div>
            )}

            {deletingTasks.some((t) => t.status === 'completed') ? (
              <div className="space-y-4">
                <div className="p-3.5 rounded-xl bg-amber-500/10 border border-amber-500/25 text-xs text-amber-300 space-y-1.5 shadow-sm shadow-amber-500/10">
                  <div className="font-semibold flex items-center space-x-1.5">
                    <AlertTriangle className="w-4 h-4 text-amber-400" />
                    <span>包含已下载完成的本地视频文件</span>
                  </div>
                  <p className="text-slate-400 leading-relaxed text-[11px]">
                    您可以仅移除任务记录以精简下载列表（保留本地已下载文件），也可以彻底删除本地视频文件以释放硬盘存储。
                  </p>
                </div>

                <div className="grid grid-cols-1 gap-2.5 pt-1">
                  <button
                    disabled={deleteOperating}
                    onClick={() => handleConfirmDelete(false)}
                    className="w-full py-2.5 px-4 rounded-xl bg-slate-800/90 hover:bg-slate-700/80 text-slate-200 hover:text-white text-xs font-semibold transition active:scale-95 border border-slate-700/60 flex items-center justify-center space-x-1.5 cursor-pointer disabled:opacity-50"
                  >
                    <span>仅删除任务记录（保留本地已下载视频）</span>
                  </button>
                  <button
                    disabled={deleteOperating}
                    onClick={() => handleConfirmDelete(true)}
                    className="w-full py-2.5 px-4 rounded-xl bg-gradient-to-r from-rose-600 to-red-600 hover:from-rose-500 hover:to-red-500 text-white text-xs font-semibold transition active:scale-95 shadow-lg shadow-rose-600/30 hover:shadow-rose-600/40 border border-rose-500/30 flex items-center justify-center space-x-1.5 cursor-pointer disabled:opacity-50"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                    <span>彻底删除任务及本地视频文件（释放磁盘空间）</span>
                  </button>
                  <button
                    disabled={deleteOperating}
                    onClick={() => setDeletingTasks(null)}
                    className="w-full py-2 px-4 rounded-xl text-slate-400 hover:text-white bg-slate-900/60 hover:bg-slate-800/80 border border-slate-800 text-xs font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
                  >
                    取消
                  </button>
                </div>
              </div>
            ) : (
              <div className="space-y-4">
                <p className="text-xs text-slate-400 leading-relaxed">
                  确定删除所选任务吗？如果任务正在下载中，将中断任务并清理临时 TS 分片缓存。
                </p>

                <div className="flex items-center justify-end space-x-3 pt-2 border-t border-slate-800/80">
                  <button
                    disabled={deleteOperating}
                    onClick={() => setDeletingTasks(null)}
                    className="px-4 py-2 rounded-xl text-slate-300 hover:text-white bg-slate-800/90 hover:bg-slate-700/80 border border-slate-700/60 text-xs font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
                  >
                    取消
                  </button>
                  <button
                    disabled={deleteOperating}
                    onClick={() => handleConfirmDelete(true)}
                    className="px-5 py-2 rounded-xl bg-gradient-to-r from-rose-600 to-red-600 hover:from-rose-500 hover:to-red-500 text-white text-xs font-semibold shadow-lg shadow-rose-600/30 hover:shadow-rose-600/40 border border-rose-500/30 transition active:scale-95 cursor-pointer disabled:opacity-50"
                  >
                    确认删除
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {/* Quick Download Speed Limit Modal (Admin) */}
      {showSpeedModal && (
        <div className="fixed inset-0 bg-black/80 backdrop-blur-md z-50 flex items-center justify-center p-4 animate-in fade-in duration-200">
          <div className="bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl max-w-sm w-full p-6 ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] space-y-4 scale-100 animate-in zoom-in-95 duration-200">
            <div className="flex items-center justify-between pb-3 border-b border-slate-800/80">
              <div className="flex items-center space-x-2.5">
                <div className="p-1.5 rounded-xl bg-indigo-500/15 border border-indigo-500/30 text-indigo-400 shadow-sm shadow-indigo-500/20">
                  <Gauge className="h-4 w-4" />
                </div>
                <h3 className="font-semibold text-white text-sm tracking-wide">调节全局下载限速</h3>
              </div>
              <button
                onClick={() => setShowSpeedModal(false)}
                className="text-slate-400 hover:text-white p-1.5 rounded-xl hover:bg-slate-800/80 transition active:scale-95 cursor-pointer"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-3.5">
              <div>
                <label className="block text-xs text-slate-300 font-medium mb-1.5">
                  最大下载带宽 (MB/s)
                </label>
                <input
                  type="number"
                  step="0.5"
                  min="0"
                  max="500"
                  value={editingSpeed}
                  onChange={(e) => setEditingSpeed(Math.max(0, parseFloat(e.target.value) || 0))}
                  placeholder="0 代表不限制"
                  className="w-full bg-slate-950 border border-slate-700/80 rounded-xl px-3.5 py-2 text-sm text-slate-100 focus:outline-none focus:border-indigo-500 focus:ring-1 focus:ring-indigo-500 transition"
                />
                <span className="text-[11px] text-slate-500 mt-1.5 block">
                  设为 0 表示解除限速，设置后即刻对所有下载任务生效
                </span>
              </div>

              <div>
                <span className="text-[11px] text-slate-400 font-medium block mb-1.5">快捷档位预设:</span>
                <div className="flex flex-wrap gap-1.5">
                  {[
                    { label: '不限速', value: 0 },
                    { label: '5 MB/s', value: 5 },
                    { label: '10 MB/s', value: 10 },
                    { label: '20 MB/s', value: 20 },
                    { label: '50 MB/s', value: 50 },
                  ].map((preset) => (
                    <button
                      key={preset.value}
                      type="button"
                      onClick={() => setEditingSpeed(preset.value)}
                      className={`px-2.5 py-1 rounded-lg text-xs font-medium transition active:scale-95 cursor-pointer ${
                        editingSpeed === preset.value
                          ? 'bg-gradient-to-r from-indigo-600 to-violet-600 text-white font-semibold shadow-sm shadow-indigo-600/30'
                          : 'bg-slate-800/80 hover:bg-slate-700/80 text-slate-300 border border-slate-700/50'
                      }`}
                    >
                      {preset.label}
                    </button>
                  ))}
                </div>
              </div>
            </div>

            <div className="flex items-center justify-end space-x-3 pt-3 border-t border-slate-800/80">
              <button
                type="button"
                disabled={savingSpeed}
                onClick={() => setShowSpeedModal(false)}
                className="px-4 py-2 rounded-xl text-slate-300 hover:text-white bg-slate-800/90 hover:bg-slate-700/80 border border-slate-700/60 text-xs font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
              >
                取消
              </button>
              <button
                type="button"
                disabled={savingSpeed}
                onClick={handleSaveSpeedLimit}
                className="px-5 py-2 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-white text-xs font-semibold transition active:scale-95 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40 border border-indigo-500/30 cursor-pointer disabled:opacity-50"
              >
                {savingSpeed ? '保存中...' : '立即应用'}
              </button>
            </div>
          </div>
        </div>
      )}
      {/* In-App Video Player Modal (Lazy loaded to split Hls.js bundle) */}
      {playingDetail && (
        <React.Suspense
          fallback={
            <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-sm">
              <div className="flex flex-col items-center space-y-3 p-6 rounded-3xl bg-slate-900 border border-slate-800 shadow-2xl text-slate-300">
                <Loader2 className="w-8 h-8 animate-spin text-indigo-400" />
                <span className="text-sm font-medium">正在加载高清播放器引擎...</span>
              </div>
            </div>
          }
        >
          <VideoPlayerModal
            detail={playingDetail}
            initialEpisode={playingInitialEp}
            onClose={() => {
              setPlayingDetail(null);
              setPlayingInitialEp(undefined);
            }}
          />
        </React.Suspense>
      )}
    </div>
  );
};
