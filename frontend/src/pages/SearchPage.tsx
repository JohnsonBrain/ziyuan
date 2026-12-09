import {
  getErrorMessage } from '../utils/error';
import React,
  { useState,
  useMemo,
  useEffect,
  useRef,
  useCallback } from 'react';
import {
  Search,
  Loader2,
  Sparkles,
  Film,
  AlertCircle,
  History,
  Trash2,
  Filter,
  ArrowUpDown,
  ChevronLeft,
  ChevronRight,
  Calendar,
  Clock,
  X,
  Flame,
  CornerDownLeft,
  Bookmark,
  Server,
  RefreshCw,
} from 'lucide-react';
import { AggregatedVideo, VideoDetail, Episode, AggregatedSource, DownloadTask, WatchHistory } from '../types';
import { api } from '../services/api';
import { VideoCard } from '../components/VideoCard';
import { useToast } from '../components/Toast';
import { useAuth } from '../context/AuthContext';
import { deduplicateSources } from '../utils/source';
import { WatchHistorySection } from '../components/search/WatchHistorySection';
import { ConfirmModal } from '../components/ConfirmModal';
import { registerAutoMergeBatch } from '../utils/autoMerge';

// Lazy load heavy modals to slim down entry bundle
const VideoPlayerModal = React.lazy(() => import('../components/VideoPlayerModal'));
const BatchDownloadModal = React.lazy(() =>
  import('../components/BatchDownloadModal').then((m) => ({ default: m.BatchDownloadModal }))
);

interface SearchPageProps {
  onGoToDownloads: () => void;
}

const HOT_KEYWORDS = ['三体', '繁花', '庆余年', '周处除三害', '流浪地球', '狂飙', '肖申克的救赎', '白夜破晓'];
const CATEGORIES = ['全部', '电影', '电视剧', '短剧', '动漫', '综艺'];
const YEARS = ['全部年份', '2026', '2025', '2024', '2023', '2022', '2021', '2020及更早'];

// Smart semantic category mapping to bridge upstream CMS subgenre tags (e.g. "科幻片", "欧美剧", "日韩动画")
const matchCategory = (typeName: string, category: string): boolean => {
  if (!typeName) return false;
  const tn = typeName.trim();
  if (category === '全部') return true;

  if (category === '电影') {
    return (
      tn.includes('电影') ||
      tn.endsWith('片') ||
      tn.includes('微电影') ||
      tn.includes('动作') ||
      tn.includes('喜剧') ||
      tn.includes('科幻') ||
      tn.includes('爱情') ||
      tn.includes('剧情') ||
      tn.includes('战争') ||
      tn.includes('恐怖') ||
      tn.includes('惊悚') ||
      tn.includes('悬疑') ||
      tn.includes('纪录')
    );
  }
  if (category === '电视剧') {
    return (
      tn.includes('电视剧') ||
      tn.includes('剧集') ||
      tn.includes('国产剧') ||
      tn.includes('欧美剧') ||
      tn.includes('韩剧') ||
      tn.includes('日剧') ||
      tn.includes('港剧') ||
      tn.includes('台剧') ||
      tn.includes('泰剧') ||
      tn.includes('海外剧') ||
      (tn.endsWith('剧') && !tn.includes('短剧'))
    );
  }
  if (category === '短剧') {
    return tn.includes('短剧') || tn.includes('微剧') || tn.includes('爽剧');
  }
  if (category === '动漫') {
    return tn.includes('动漫') || tn.includes('动画') || tn.includes('国漫') || tn.includes('日漫') || tn.includes('番剧');
  }
  if (category === '综艺') {
    return tn.includes('综艺') || tn.includes('真人秀') || tn.includes('脱口秀') || tn.includes('晚会') || tn.includes('演艺');
  }
  return tn.includes(category);
};

type SortType = 'default' | 'sources' | 'year';

interface SearchCacheState {
  keyword: string;
  results: AggregatedVideo[];
  hasSearched: boolean;
  selectedCategory: string;
  selectedYear: string;
  sortBy: SortType;
  currentPage: number;
  pageSize: number;
}

const loadSearchCache = (): SearchCacheState => {
  try {
    const raw = sessionStorage.getItem('zy_search_cache');
    if (raw) {
      return JSON.parse(raw);
    }
  } catch (_) {}
  return {
    keyword: '',
    results: [],
    hasSearched: false,
    selectedCategory: '全部',
    selectedYear: '全部年份',
    sortBy: 'default',
    currentPage: 1,
    pageSize: 15,
  };
};

export const SearchPage: React.FC<SearchPageProps> = ({ onGoToDownloads }) => {
  const { user, openLoginModal } = useAuth();
  const { success, error, info } = useToast();

  // Keep the latest user in a ref: the "login then continue download" callback is
  // stored in AuthContext and would otherwise execute a stale closure that still sees
  // user === null, reopening the login modal instead of submitting the task.
  const userRef = useRef(user);
  userRef.current = user;

  const cachedState = useMemo(() => loadSearchCache(), []);
  const [keyword, setKeyword] = useState(cachedState.keyword);
  const [loading, setLoading] = useState(false);
  const [streamProgress, setStreamProgress] = useState<{ finished: number; total: number; source: string } | null>(null);
  const [results, setResults] = useState<AggregatedVideo[]>(cachedState.results);
  // Mirror of results so async handlers can merge into the latest list without doing
  // work (side effects, toasts) inside a setState updater.
  const resultsRef = useRef<AggregatedVideo[]>(cachedState.results);
  resultsRef.current = results;
  const [hasSearched, setHasSearched] = useState(cachedState.hasSearched);
  const [detailLoading, setDetailLoading] = useState(false);
  const [activeVideo, setActiveVideo] = useState<AggregatedVideo | null>(null);

  // Filters
  const [selectedCategory, setSelectedCategory] = useState(cachedState.selectedCategory);
  const [selectedYear, setSelectedYear] = useState(cachedState.selectedYear);
  const [sortBy, setSortBy] = useState<SortType>(cachedState.sortBy);

  // Pagination
  const [currentPage, setCurrentPage] = useState(cachedState.currentPage);
  const [pageSize, setPageSize] = useState(cachedState.pageSize);
  const [upstreamPage, setUpstreamPage] = useState<number>(1);
  const [hasMoreUpstream, setHasMoreUpstream] = useState<boolean>(true);
  // Consecutive empty upstream pages. Sources paginate sparsely, so one empty page does
  // not mean the end of the catalogue.
  const emptyUpstreamPagesRef = useRef(0);
  const [loadingMoreUpstream, setLoadingMoreUpstream] = useState<boolean>(false);

  // Source site filter
  const [selectedSourceFilter, setSelectedSourceFilter] = useState('全部来源');

  // Local Favorites (User-scoped in browser localStorage for multi-account isolation)
  const getFavStorageKey = (userId?: string | number) => (userId ? `zy_fav_videos_${userId}` : 'zy_fav_videos_guest');

  const [favorites, setFavorites] = useState<AggregatedVideo[]>(() => {
    try {
      const key = getFavStorageKey(user?.id);
      const saved = localStorage.getItem(key);
      if (saved) return JSON.parse(saved);

      // Smooth fallback/migration from legacy global key 'zy_fav_videos'
      const legacy = localStorage.getItem('zy_fav_videos');
      if (legacy) {
        const parsed = JSON.parse(legacy);
        try { localStorage.setItem(key, legacy); } catch (_) {}
        return parsed;
      }
      return [];
    } catch {
      return [];
    }
  });

  // Re-sync favorites whenever user logs in, logs out, or switches accounts
  // and seamlessly merge guest favorites into the logged-in account
  useEffect(() => {
    try {
      const key = getFavStorageKey(user?.id);
      const saved = localStorage.getItem(key);
      let currentFavs: AggregatedVideo[] = [];

      if (saved) {
        currentFavs = JSON.parse(saved);
      } else {
        const legacy = localStorage.getItem('zy_fav_videos');
        if (legacy) {
          currentFavs = JSON.parse(legacy);
          try { localStorage.setItem(key, legacy); } catch (_) {}
        }
      }

      // Seamless guest favorites merge upon user login
      if (user?.id) {
        const guestRaw = localStorage.getItem('zy_fav_videos_guest');
        if (guestRaw) {
          try {
            const guestFavs: AggregatedVideo[] = JSON.parse(guestRaw);
            if (Array.isArray(guestFavs) && guestFavs.length > 0) {
              const existingTitles = new Set(currentFavs.map((f) => f.title));
              const newFromGuest = guestFavs.filter((f) => !existingTitles.has(f.title));
              if (newFromGuest.length > 0) {
                currentFavs = [...newFromGuest, ...currentFavs];
                localStorage.setItem(key, JSON.stringify(currentFavs));
                success(`已将访客模式下的 ${newFromGuest.length} 部追剧收藏无缝合并至当前账户！`);
              }
              // Clean up guest favorites after successful merge
              localStorage.removeItem('zy_fav_videos_guest');
            }
          } catch (_) {}
        }
      }

      setFavorites(currentFavs);
    } catch {
      setFavorites([]);
    }
  }, [user?.id, success]);

  const favoriteTitles = useMemo(() => new Set(favorites.map((f) => f.title)), [favorites]);

  const toggleFavorite = useCallback((video: AggregatedVideo) => {
    setFavorites((prev) => {
      const exists = prev.some((v) => v.title === video.title);
      let updated: AggregatedVideo[];
      if (exists) {
        updated = prev.filter((v) => v.title !== video.title);
        info(`已将《${video.title}》从追剧收藏中移出`);
      } else {
        updated = [video, ...prev];
        success(`已将《${video.title}》加入我的追剧收藏！`);
      }
      try {
        const key = getFavStorageKey(user?.id);
        localStorage.setItem(key, JSON.stringify(updated));
      } catch (_) {}
      return updated;
    });
  }, [user?.id, info, success]);

  // Compute unique sources across current search results
  const availableSourcesList = useMemo(() => {
    const list = new Set<string>();
    results.forEach((r) => {
      r.sources.forEach((s) => {
        if (s.sourceName) list.add(s.sourceName);
      });
    });
    return Array.from(list);
  }, [results]);

  // Persist search state to sessionStorage so F5 or tab restoration never loses results
  useEffect(() => {
    try {
      const stateToSave: SearchCacheState = {
        keyword,
        results,
        hasSearched,
        selectedCategory,
        selectedYear,
        sortBy,
        currentPage,
        pageSize,
      };
      sessionStorage.setItem('zy_search_cache', JSON.stringify(stateToSave));
    } catch (_) {}
  }, [keyword, results, hasSearched, selectedCategory, selectedYear, sortBy, currentPage, pageSize]);

  // Search History from localStorage
  const [history, setHistory] = useState<string[]>(() => {
    try {
      const saved = localStorage.getItem('zy_search_history');
      return saved ? JSON.parse(saved) : [];
    } catch {
      return [];
    }
  });
  const [showAllHistory, setShowAllHistory] = useState(false);
  const HISTORY_LIMIT = 8;

  // Modals state
  const [playingDetail, setPlayingDetail] = useState<VideoDetail | null>(null);
  const [playingInitialEp, setPlayingInitialEp] = useState<Episode | undefined>(undefined);
  const [downloadDetail, setDownloadDetail] = useState<VideoDetail | null>(null);
  const [existingTasks, setExistingTasks] = useState<DownloadTask[]>([]);

  // Group download tasks by title to provide instant download status badges on video cards
  const downloadSummaryByTitle = useMemo(() => {
    const map = new Map<string, { total: number; completed: number; active: number }>();
    if (!existingTasks || existingTasks.length === 0) return map;

    for (const t of existingTasks) {
      if (!t.title) continue;
      const key = t.title.trim().toLowerCase();
      const current = map.get(key) || { total: 0, completed: 0, active: 0 };
      current.total += 1;
      if (t.status === 'completed') {
        current.completed += 1;
      } else if (t.status === 'downloading' || t.status === 'pending' || t.status === 'merging') {
        current.active += 1;
      }
      map.set(key, current);
    }
    return map;
  }, [existingTasks]);

  // Cloud Watch History state
  const [watchHistoryList, setWatchHistoryList] = useState<WatchHistory[]>([]);
  const [watchHistoryLoading, setWatchHistoryLoading] = useState(false);

  const fetchWatchHistory = async () => {
    if (!user) {
      setWatchHistoryList([]);
      return;
    }
    setWatchHistoryLoading(true);
    try {
      const list = await api.getWatchHistory(100);
      setWatchHistoryList(list || []);
    } catch (err) {
      console.warn('Failed to load watch history:', err);
    } finally {
      setWatchHistoryLoading(false);
    }
  };

  useEffect(() => {
    if (user) {
      fetchWatchHistory();
      api.getDownloadTasks().then(tasks => setExistingTasks(tasks || [])).catch(() => {});
    } else {
      setWatchHistoryList([]);
      setExistingTasks([]);
    }
  }, [user?.id]);

  const [showClearHistoryConfirm, setShowClearHistoryConfirm] = useState(false);
  const [clearingHistory, setClearingHistory] = useState(false);

  const handleDeleteWatchHistory = async (id: string, e: React.MouseEvent) => {
    e.stopPropagation();
    try {
      await api.deleteWatchHistory(id);
      const targetItem = watchHistoryList.find((item) => item.id === id);
      const targetTitle = targetItem ? targetItem.videoTitle.trim().toLowerCase() : '';
      setWatchHistoryList((prev) =>
        prev.filter((item) => item.id !== id && (!targetTitle || item.videoTitle.trim().toLowerCase() !== targetTitle))
      );
      info('已删除该部影视观看历史');
    } catch (err) {
      error(`删除失败: ${getErrorMessage(err) || err}`);
    }
  };

  const handleClearWatchHistory = () => {
    setShowClearHistoryConfirm(true);
  };

  const handleConfirmClearWatchHistory = async () => {
    setClearingHistory(true);
    try {
      await api.clearWatchHistory();
      setWatchHistoryList([]);
      setShowClearHistoryConfirm(false);
      success('已清空全部观看历史记录');
    } catch (err) {
      error(`清空失败: ${getErrorMessage(err) || err}`);
    } finally {
      setClearingHistory(false);
    }
  };

  const handlePlayFromHistory = async (item: WatchHistory) => {
    setDetailLoading(true);
    try {
      let targetVideo =
        results.find((v) => v.title === item.videoTitle) ||
        favorites.find((v) => v.title === item.videoTitle);

      if (!targetVideo) {
        const searchRes = await api.searchVideos(item.videoTitle, 1);
        const found =
          (searchRes.results || []).find((v) => v.title === item.videoTitle) ||
          (searchRes.results || [])[0];
        if (found) {
          targetVideo = {
            ...found,
            sources: deduplicateSources(found.sources),
          };
        }
      }

      if (!targetVideo || !targetVideo.sources || targetVideo.sources.length === 0) {
        error(`未能找到《${item.videoTitle}》的可用在线播放线路`);
        return;
      }

      setActiveVideo(targetVideo);
      const detail = await fetchVideoDetailWithFallback(targetVideo);
      setPlayingInitialEp({ name: item.episodeName, url: '' });
      setPlayingDetail(detail);
    } catch (err) {
      error(`无法加载播放线路: ${getErrorMessage(err) || err}`);
    } finally {
      setDetailLoading(false);
    }
  };

  const saveHistory = (term: string) => {
    const clean = term.trim();
    if (!clean) return;
    const next = [clean, ...history.filter((h) => h !== clean)].slice(0, 20);
    setHistory(next);
    try {
      localStorage.setItem('zy_search_history', JSON.stringify(next));
    } catch (_) {}
  };

  const clearHistory = () => {
    setHistory([]);
    try {
      localStorage.removeItem('zy_search_history');
    } catch (_) {}
  };

  const removeHistoryItem = (term: string) => {
    const next = history.filter((h) => h !== term);
    setHistory(next);
    try {
      localStorage.setItem('zy_search_history', JSON.stringify(next));
    } catch (_) {}
  };

  // Search Dropdown & Suggestion State
  const [isSearchFocused, setIsSearchFocused] = useState(false);
  const searchContainerRef = useRef<HTMLDivElement | null>(null);
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const abortControllerRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      abortControllerRef.current?.abort();
    };
  }, []);

  // Close search suggestions on click outside
  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (searchContainerRef.current && !searchContainerRef.current.contains(e.target as Node)) {
        setIsSearchFocused(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, []);

  // Keyboard shortcut: Ctrl+K / Cmd+K or "/" to focus search input
  useEffect(() => {
    const handleGlobalKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        searchInputRef.current?.focus();
        searchInputRef.current?.select();
        setIsSearchFocused(true);
      } else if (
        e.key === '/' &&
        document.activeElement?.tagName !== 'INPUT' &&
        document.activeElement?.tagName !== 'TEXTAREA'
      ) {
        e.preventDefault();
        searchInputRef.current?.focus();
        setIsSearchFocused(true);
      }
    };
    window.addEventListener('keydown', handleGlobalKeyDown);
    return () => window.removeEventListener('keydown', handleGlobalKeyDown);
  }, []);

  // Deep linking: restore query params from URL search query on mount and support browser back/forward
  useEffect(() => {
    try {
      const params = new URLSearchParams(window.location.search);
      const q = params.get('wd');
      const cat = params.get('cat');
      const yr = params.get('year');
      if (cat && (CATEGORIES.includes(cat) || cat === '我的追剧' || cat === '观看历史')) {
        setSelectedCategory(cat);
      }
      if (yr && YEARS.includes(yr)) {
        setSelectedYear(yr);
      }
      if (q && q.trim()) {
        setKeyword(q.trim());
        handleSearch(q.trim());
      }
    } catch (_) {}

    const handlePopState = () => {
      try {
        const params = new URLSearchParams(window.location.search);
        const q = params.get('wd') || '';
        const cat = params.get('cat') || '全部';
        const yr = params.get('year') || '全部年份';
        setKeyword(q);
        setSelectedCategory(cat);
        setSelectedYear(yr);
        if (q.trim()) {
          handleSearch(q.trim());
        }
      } catch (_) {}
    };

    window.addEventListener('popstate', handlePopState);
    return () => window.removeEventListener('popstate', handlePopState);
  }, []);

  // Keep browser URL synchronized with current search and filters
  useEffect(() => {
    try {
      const params = new URLSearchParams(window.location.search);
      if (keyword.trim()) {
        params.set('wd', keyword.trim());
      } else {
        params.delete('wd');
      }

      if (selectedCategory && selectedCategory !== '全部') {
        params.set('cat', selectedCategory);
      } else {
        params.delete('cat');
      }

      if (selectedYear && selectedYear !== '全部年份') {
        params.set('year', selectedYear);
      } else {
        params.delete('year');
      }

      const queryString = params.toString();
      const newUrl = window.location.pathname + (queryString ? `?${queryString}` : '');
      window.history.replaceState(null, '', newUrl);
    } catch (_) {}
  }, [keyword, selectedCategory, selectedYear]);

  const trimmedKeyword = keyword.trim().toLowerCase();
  const matchedHistory = useMemo(() => {
    if (!trimmedKeyword) return history.slice(0, 8);
    return history.filter((h) => h.toLowerCase().includes(trimmedKeyword)).slice(0, 6);
  }, [history, trimmedKeyword]);

  const matchedHotKeywords = useMemo(() => {
    if (!trimmedKeyword) return [];
    return HOT_KEYWORDS.filter(
      (k) => k.toLowerCase().includes(trimmedKeyword) && !history.includes(k)
    ).slice(0, 4);
  }, [trimmedKeyword, history]);

  const allSuggestions = useMemo(() => {
    return [...matchedHistory, ...matchedHotKeywords];
  }, [matchedHistory, matchedHotKeywords]);

  const [activeSuggestionIdx, setActiveSuggestionIdx] = useState<number | null>(null);
  const [isComposing, setIsComposing] = useState(false);

  useEffect(() => {
    setActiveSuggestionIdx(null);
  }, [keyword]);

  const handleSearch = async (queryToSearch = keyword) => {
    const q = queryToSearch.trim();
    if (!q) return;

    // Abort any in-flight search request to prevent race conditions and save bandwidth
    if (abortControllerRef.current) {
      abortControllerRef.current.abort();
    }
    const controller = new AbortController();
    abortControllerRef.current = controller;

    setIsSearchFocused(false);
    setKeyword(q);
    saveHistory(q);

    // If searching while on custom tabs (favorites or watch history), auto-switch to '全部' to display search results
    if (selectedCategory === '我的追剧' || selectedCategory === '观看历史') {
      setSelectedCategory('全部');
    }

    setResults([]);
    setLoading(true);
    setHasSearched(true);
    setCurrentPage(1);
    setUpstreamPage(1);
    setHasMoreUpstream(true);
    emptyUpstreamPagesRef.current = 0;
    setStreamProgress(null);

    const titleMap = new Map<string, AggregatedVideo>();

    const updateResultsWithBatch = (newItems: AggregatedVideo[]) => {
      let changed = false;
      for (const item of newItems) {
        const normTitle = item.title.trim().toLowerCase();
        if (titleMap.has(normTitle)) {
          const existing = titleMap.get(normTitle)!;
          const combinedSources = deduplicateSources([...existing.sources, ...item.sources]);
          const posterUpdated = !existing.poster && Boolean(item.poster);
          const actorUpdated = !existing.actor && Boolean(item.actor);
          const contentUpdated = !existing.content && Boolean(item.content);
          const sourcesChanged = combinedSources.length !== existing.sources.length;

          if (sourcesChanged || posterUpdated || actorUpdated || contentUpdated) {
            titleMap.set(normTitle, {
              ...existing,
              sources: combinedSources,
              poster: existing.poster || item.poster,
              actor: existing.actor || item.actor,
              content: existing.content || item.content,
            });
            changed = true;
          }
        } else {
          titleMap.set(normTitle, {
            ...item,
            sources: deduplicateSources(item.sources),
          });
          changed = true;
        }
      }
      if (changed) {
        setResults(Array.from(titleMap.values()));
      }
    };

    try {
      await api.searchVideosStream(q, {
        page: 1,
        signal: controller.signal,
        onBatch: (ev) => {
          if (controller.signal.aborted) return;
          setStreamProgress({
            finished: ev.finishedSources,
            total: ev.totalSources,
            source: ev.source,
          });
          if (ev.items && ev.items.length > 0) {
            updateResultsWithBatch(ev.items);
          }
        },
        onDone: () => {
          if (controller.signal.aborted) return;
          setStreamProgress(null);
          setLoading(false);
          const totalFound = titleMap.size;
          if (totalFound > 0) {
            success(`聚合搜索完成，共找到 ${totalFound} 部相关影视`);
          } else {
            info('未搜索到匹配结果');
          }
        },
        onError: (err) => {
          if (controller.signal.aborted) return;
          console.warn('Stream search warning:', err);
          setStreamProgress(null);
          setLoading(false);
          // The backend ends the stream after an error event without sending "done", so
          // this used to leave the user staring at an empty page with no explanation.
          if (titleMap.size > 0) {
            info('部分采集源响应异常，当前结果可能不完整');
          } else {
            error(`搜索失败: ${getErrorMessage(err) || '上游采集源响应异常，请稍后重试'}`);
          }
        },
      });
    } catch (err) {
      if ((err instanceof Error && err.name === 'AbortError') || controller.signal.aborted) {
        return;
      }
      // Fallback to traditional single-shot search
      try {
        const data = await api.searchVideos(q, 1, [], controller.signal);
        if (controller.signal.aborted) return;

        const sanitized = (data.results || []).map((v) => ({
          ...v,
          sources: deduplicateSources(v.sources),
        }));
        setResults(sanitized);
        if (sanitized.length > 0) {
          success(`聚合搜索完成，共找到 ${sanitized.length} 部相关影视`);
        } else {
          info('未搜索到匹配结果');
        }
      } catch (fallbackErr) {
        if (!(fallbackErr instanceof Error && fallbackErr.name === 'AbortError') && !controller.signal.aborted) {
          error(`搜索失败: ${getErrorMessage(fallbackErr) || fallbackErr}`);
        }
      } finally {
        if (!controller.signal.aborted) {
          setLoading(false);
          setStreamProgress(null);
        }
      }
    } finally {
      if (!controller.signal.aborted) {
        setLoading(false);
        setStreamProgress(null);
      }
    }
  };

  const handleLoadMoreUpstream = async () => {
    const q = keyword.trim();
    if (!q || loading || loadingMoreUpstream || !hasMoreUpstream) return;
    const nextPage = upstreamPage + 1;
    setLoadingMoreUpstream(true);
    try {
      const data = await api.searchVideos(q, nextPage, []);
      const newItems = (data.results || []).map((v) => ({
        ...v,
        sources: deduplicateSources(v.sources),
      }));

      if (newItems.length === 0) {
        // Sources paginate sparsely: one empty page does not mean the catalogue is
        // exhausted, so keep going for a few pages before giving up.
        emptyUpstreamPagesRef.current += 1;
        setUpstreamPage(nextPage);
        if (emptyUpstreamPagesRef.current >= 3) {
          setHasMoreUpstream(false);
          info('上游采集站已无更多匹配影视数据');
        } else {
          info(`第 ${nextPage} 页暂无数据，可继续尝试下一页`);
        }
      } else {
        emptyUpstreamPagesRef.current = 0;
        setUpstreamPage(nextPage);
        const titleMap = new Map<string, AggregatedVideo>();
        for (const item of resultsRef.current) {
          titleMap.set(item.title.trim().toLowerCase(), item);
        }
        let addedCount = 0;
        for (const item of newItems) {
          const normTitle = item.title.trim().toLowerCase();
          if (titleMap.has(normTitle)) {
            const existing = titleMap.get(normTitle)!;
            const combinedSources = deduplicateSources([...existing.sources, ...item.sources]);
            titleMap.set(normTitle, {
              ...existing,
              sources: combinedSources,
              poster: existing.poster || item.poster,
              actor: existing.actor || item.actor,
              content: existing.content || item.content,
            });
          } else {
            titleMap.set(normTitle, item);
            addedCount++;
          }
        }
        const merged = Array.from(titleMap.values());
        resultsRef.current = merged;
        setResults(merged);
        success(`第 ${nextPage} 页加载完成，新增 ${addedCount} 部影视，聚合源线路已同步更新`);
      }
    } catch (err) {
      error(`抓取更多聚合数据失败: ${getErrorMessage(err) || err}`);
    } finally {
      setLoadingMoreUpstream(false);
    }
  };

  const fetchVideoDetailWithFallback = async (
    video: AggregatedVideo,
    targetSource?: AggregatedSource
  ): Promise<VideoDetail> => {
    const cleanSources = deduplicateSources(video.sources);
    const candidateSources = targetSource
      ? [targetSource, ...cleanSources.filter((s) => s.sourceId !== targetSource.sourceId || String(s.vodId) !== String(targetSource.vodId))]
      : cleanSources;

    let lastError: unknown = null;
    for (let i = 0; i < candidateSources.length; i++) {
      const src = candidateSources[i];
      try {
        const detail = await api.getVideoDetail(src.sourceId, src.vodId);
        if (detail && detail.playlists && detail.playlists.some((p) => p.episodes && p.episodes.length > 0)) {
          if (i > 0) {
            info(`首选源未响应，已自动平滑降级切换至备用源:「${src.sourceName}」`);
          }
          return detail;
        }
      } catch (err) {
        lastError = err;
        console.warn(`Source ${src.sourceName} failed:`, err);
      }
    }
    throw new Error(lastError ? getErrorMessage(lastError) : '所有聚合线路均未响应');
  };

  const handleOpenPlay = useCallback(async (video: AggregatedVideo, specificSource?: AggregatedSource) => {
    // Explicitly reset initial episode anchor to isolate from previous watch history clicks
    setPlayingInitialEp(undefined);
    const cleanVideo = {
      ...video,
      sources: deduplicateSources(video.sources),
    };
    if (cleanVideo.sources.length === 0) {
      error('该影视暂无可用采集线路');
      return;
    }
    setDetailLoading(true);
    setActiveVideo(cleanVideo);
    try {
      const detail = await fetchVideoDetailWithFallback(cleanVideo, specificSource);
      setPlayingDetail(detail);
    } catch (err) {
      error(`加载播放线路失败: ${getErrorMessage(err) || err}`);
    } finally {
      setDetailLoading(false);
    }
  }, [error]);

  const handleOpenDownload = useCallback(async (video: AggregatedVideo, specificSource?: AggregatedSource) => {
    setPlayingInitialEp(undefined);
    const cleanVideo = {
      ...video,
      sources: deduplicateSources(video.sources),
    };
    if (cleanVideo.sources.length === 0) {
      error('该影视暂无可用采集线路');
      return;
    }
    setDetailLoading(true);
    setActiveVideo(cleanVideo);
    try {
      const [detail, tasks] = await Promise.all([
        fetchVideoDetailWithFallback(cleanVideo, specificSource),
        api.getDownloadTasks().catch(() => [] as DownloadTask[]),
      ]);
      setExistingTasks(tasks || []);
      setDownloadDetail(detail);
    } catch (err) {
      error(`加载下载资源失败: ${getErrorMessage(err) || err}`);
    } finally {
      setDetailLoading(false);
    }
  }, [error]);

  const handleSwitchSourceInModal = async (source: AggregatedSource) => {
    if (!activeVideo) return;
    setDetailLoading(true);
    try {
      const detail = await api.getVideoDetail(source.sourceId, source.vodId);
      if (playingDetail) {
        setPlayingDetail(detail);
      }
      if (downloadDetail) {
        setDownloadDetail(detail);
      }
      success(`已切换至采集源「${source.sourceName}」`);
    } catch (err) {
      error(`切换线路失败: ${getErrorMessage(err) || err}`);
    } finally {
      setDetailLoading(false);
    }
  };

  const handleSubmitDownload = async (title: string, sourceName: string, episodes: Episode[], autoMerge?: boolean) => {
    const currentUser = userRef.current;
    if (!currentUser) {
      info('请先登录后再提交下载任务');
      openLoginModal(() => {
        handleSubmitDownload(title, sourceName, episodes, autoMerge);
        setDownloadDetail(null);
      });
      throw new Error('AUTH_REQUIRED');
    }
    const createdTasks = await api.createDownloadTasks(title, sourceName, episodes, autoMerge);
    // Register the batch with the client-side auto-merge queue. The server also merges
    // autonomously; the queue exists to surface the completion toast and to retry when
    // the server-side merge fails.
    if (autoMerge && createdTasks.length >= 2) {
      const batchId = createdTasks.find((t) => t.autoMergeBatchId)?.autoMergeBatchId;
      if (batchId) {
        registerAutoMergeBatch(
          title,
          createdTasks.map((t) => t.id),
          `${title} - 全集合并.mp4`,
          currentUser.id
        );
      }
    }
    success(`成功将 ${episodes.length} 集加入下载调度队列！`);
    // Refresh existing tasks in background
    api.getDownloadTasks().then(tasks => setExistingTasks(tasks || [])).catch(() => {});
  };

  // Filter and sort results
  const filteredAndSortedResults = useMemo(() => {
    if (selectedCategory === '观看历史') return [];
    const baseList = selectedCategory === '我的追剧' ? favorites : results;

    let list = baseList.filter((item) => {
      // Category filter with semantic subgenre matching
      if (
        selectedCategory !== '全部' &&
        selectedCategory !== '我的追剧' &&
        selectedCategory !== '观看历史' &&
        !matchCategory(item.typeName, selectedCategory)
      ) {
        return false;
      }
      // Year filter
      if (selectedYear !== '全部年份') {
        const yStr = String(item.year || '').trim();
        if (!yStr) return false;
        if (selectedYear === '2020及更早') {
          const y = parseInt(yStr, 10);
          if (isNaN(y) || y > 2020) return false;
        } else if (!yStr.includes(selectedYear)) {
          return false;
        }
      }
      // Source site filter (only applies to search results)
      if (selectedCategory !== '我的追剧' && selectedSourceFilter !== '全部来源') {
        const hasSource = (item.sources || []).some((s) => s.sourceName === selectedSourceFilter);
        if (!hasSource) return false;
      }
      return true;
    });

    // Sorting
    if (sortBy === 'sources') {
      list = [...list].sort((a, b) => b.sources.length - a.sources.length);
    } else if (sortBy === 'year') {
      list = [...list].sort((a, b) => (b.year || '').localeCompare(a.year || ''));
    }

    return list;
  }, [results, favorites, selectedCategory, selectedYear, sortBy, selectedSourceFilter]);

  // Pagination calculation
  const totalItems = filteredAndSortedResults.length;
  const totalPages = Math.max(1, Math.ceil(totalItems / pageSize));
  const currentSafePage = Math.max(1, Math.min(currentPage, totalPages));

  useEffect(() => {
    if (currentPage > totalPages) {
      setCurrentPage(totalPages);
    } else if (currentPage < 1) {
      setCurrentPage(1);
    }
  }, [currentPage, totalPages]);

  const paginatedResults = useMemo(() => {
    const start = (currentSafePage - 1) * pageSize;
    return filteredAndSortedResults.slice(start, start + pageSize);
  }, [filteredAndSortedResults, currentSafePage, pageSize]);

  return (
    <div className="space-y-7">
      {/* Search Header Banner */}
      <div className="relative py-12 sm:py-16 px-4 sm:px-8 rounded-3xl bg-slate-900/80 border border-indigo-500/20 text-center shadow-2xl overflow-hidden backdrop-blur-xl">
        {/* Ambient radial glows */}
        <div className="absolute -top-32 -left-32 w-80 sm:w-96 h-80 sm:h-96 bg-indigo-500/25 rounded-full blur-3xl pointer-events-none animate-pulse duration-1000" />
        <div className="absolute -bottom-32 -right-32 w-80 sm:w-96 h-80 sm:h-96 bg-purple-600/20 rounded-full blur-3xl pointer-events-none" />
        {/* Micro dot-grid texture */}
        <div className="absolute inset-0 bg-[radial-gradient(#4f46e5_1px,transparent_1px)] [background-size:24px_24px] opacity-15 pointer-events-none" />

        <div className="max-w-3xl mx-auto space-y-5 relative z-10">
          {/* Top Pill Status Badge */}
          <div className="inline-flex items-center space-x-2 px-3.5 py-1.5 rounded-full bg-indigo-500/10 border border-indigo-500/30 text-indigo-300 text-xs font-medium shadow-inner shadow-indigo-500/10 hover:border-indigo-400/50 transition">
            <span className="relative flex h-2 w-2">
              <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-emerald-400 opacity-75" />
              <span className="relative inline-flex rounded-full h-2 w-2 bg-emerald-500" />
            </span>
            <span className="font-semibold tracking-wide">全网 70+ CMS 采集站实时毫秒级并发聚合</span>
          </div>

          {/* Title & Slogan */}
          <h1 className="text-3xl sm:text-5xl font-black text-white tracking-tight leading-tight">
            <span className="bg-gradient-to-r from-white via-indigo-100 to-indigo-300 bg-clip-text text-transparent">
              影视资源聚合搜索
            </span>
            <span className="text-indigo-400 font-extrabold ml-2 sm:ml-3">PRO</span>
          </h1>

          <p className="text-xs sm:text-sm text-slate-400 max-w-xl mx-auto leading-relaxed">
            多源智能合并去重 · HLS 原生无缝秒播 · 内置 FFmpeg 转封装 · 剧集高速多线程下载
          </p>

          {/* Search Bar Container with Spotlight Style & Gradient Border */}
          <div ref={searchContainerRef} className="relative max-w-2xl mx-auto z-20 pt-1">
            <div className="relative group p-[2px] rounded-2xl bg-gradient-to-r from-indigo-500/40 via-purple-500/40 to-indigo-500/40 hover:from-indigo-500/70 hover:via-purple-500/70 hover:to-indigo-500/70 focus-within:from-indigo-500 focus-within:via-purple-500 focus-within:to-indigo-500 transition-all duration-300 shadow-xl shadow-indigo-950/40 focus-within:shadow-[0_0_35px_rgba(99,102,241,0.3)]">
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  if (isComposing) return;
                  if (
                    isSearchFocused &&
                    activeSuggestionIdx !== null &&
                    activeSuggestionIdx >= 0 &&
                    activeSuggestionIdx < allSuggestions.length
                  ) {
                    const selected = allSuggestions[activeSuggestionIdx];
                    setIsSearchFocused(false);
                    setActiveSuggestionIdx(null);
                    handleSearch(selected);
                  } else {
                    setIsSearchFocused(false);
                    setActiveSuggestionIdx(null);
                    handleSearch();
                  }
                }}
                className="flex flex-row items-center bg-slate-950/95 backdrop-blur-xl rounded-[14px] p-1.5 transition-all"
              >
                <div className="pl-3.5 pr-1 text-indigo-400 flex items-center justify-center shrink-0">
                  <Search className="h-5 w-5 transition-transform duration-200 group-hover:scale-110" />
                </div>
                <input
                  ref={searchInputRef}
                  type="text"
                  value={keyword}
                  onCompositionStart={() => setIsComposing(true)}
                  onCompositionEnd={() => setIsComposing(false)}
                  onFocus={() => setIsSearchFocused(true)}
                  onChange={(e) => {
                    setKeyword(e.target.value);
                    setIsSearchFocused(true);
                  }}
                  onKeyDown={(e) => {
                    if (e.nativeEvent.isComposing || isComposing) return;
                    if (e.key === 'Escape') {
                      setIsSearchFocused(false);
                      setActiveSuggestionIdx(null);
                    } else if (e.key === 'ArrowDown') {
                      if (!isSearchFocused) {
                        setIsSearchFocused(true);
                        return;
                      }
                      if (allSuggestions.length === 0) return;
                      e.preventDefault();
                      setActiveSuggestionIdx((prev) => {
                        if (prev === null) return 0;
                        return (prev + 1) % allSuggestions.length;
                      });
                    } else if (e.key === 'ArrowUp') {
                      if (!isSearchFocused || allSuggestions.length === 0) return;
                      e.preventDefault();
                      setActiveSuggestionIdx((prev) => {
                        if (prev === null) return allSuggestions.length - 1;
                        return (prev - 1 + allSuggestions.length) % allSuggestions.length;
                      });
                    } else if (e.key === 'Enter') {
                      if (
                        isSearchFocused &&
                        activeSuggestionIdx !== null &&
                        activeSuggestionIdx >= 0 &&
                        activeSuggestionIdx < allSuggestions.length
                      ) {
                        e.preventDefault();
                        const selected = allSuggestions[activeSuggestionIdx];
                        setIsSearchFocused(false);
                        setActiveSuggestionIdx(null);
                        handleSearch(selected);
                      }
                    }
                  }}
                  placeholder="搜索影片、电视剧、短剧、动漫关键词..."
                  className="flex-1 min-w-0 bg-transparent border-0 px-3 py-2.5 text-sm sm:text-base text-slate-100 placeholder-slate-500 focus:outline-none"
                />
                {keyword && (
                  <button
                    type="button"
                    onClick={() => {
                      setKeyword('');
                      setIsSearchFocused(true);
                      searchInputRef.current?.focus();
                    }}
                    className="shrink-0 p-2 sm:p-1.5 mr-1 sm:mr-1.5 text-slate-400 hover:text-white hover:bg-slate-800/80 active:bg-slate-700/80 rounded-xl transition cursor-pointer flex items-center justify-center touch-manipulation group/clear"
                    title="清空输入内容"
                    aria-label="清空输入内容"
                  >
                    <X className="h-4 w-4 transition-transform group-hover/clear:scale-110" />
                  </button>
                )}
                <kbd className="hidden md:inline-flex shrink-0 items-center space-x-0.5 px-2 py-1 text-[11px] font-mono text-slate-400 bg-slate-900 border border-slate-700/80 rounded-lg mr-2 select-none shadow-xs">
                  <span className="text-[10px]">Ctrl</span>
                  <span>K</span>
                </kbd>
                <button
                  type="submit"
                  disabled={loading || !keyword.trim()}
                  className={`shrink-0 whitespace-nowrap flex flex-row items-center justify-center space-x-1.5 px-4 sm:px-7 py-2.5 sm:py-3 rounded-xl text-sm font-semibold text-white transition-all transform active:scale-95 ${
                    loading || !keyword.trim()
                      ? 'bg-indigo-600/40 text-slate-400 cursor-not-allowed'
                      : 'bg-gradient-to-r from-indigo-600 via-indigo-500 to-violet-600 hover:from-indigo-500 hover:to-violet-500 shadow-lg shadow-indigo-600/35 hover:shadow-indigo-600/50 cursor-pointer font-bold'
                  }`}
                >
                  {loading ? (
                    <Loader2 className="h-4 w-4 animate-spin shrink-0" />
                  ) : (
                    <>
                      <span className="whitespace-nowrap select-none font-bold">搜索</span>
                      <CornerDownLeft className="h-3.5 w-3.5 opacity-70 hidden sm:inline shrink-0" />
                    </>
                  )}
                </button>
              </form>
            </div>

            {/* Auto-suggest & History Dropdown */}
            {isSearchFocused && (matchedHistory.length > 0 || matchedHotKeywords.length > 0) && (
              <div className="absolute top-full left-0 right-0 mt-2 bg-slate-900/95 backdrop-blur-xl border border-slate-700/80 rounded-2xl shadow-2xl overflow-hidden text-left z-30 animate-in fade-in slide-in-from-top-1 duration-150">
                <div className="p-3 space-y-3">
                  {matchedHistory.length > 0 && (
                    <div>
                      <div className="flex items-center justify-between px-2.5 py-1 text-[11px] font-medium text-slate-400">
                        <span className="flex items-center space-x-1">
                          <History className="h-3 w-3 text-indigo-400" />
                          <span>{trimmedKeyword ? '历史搜索匹配' : '最近搜索'}</span>
                        </span>
                        {!trimmedKeyword && (
                          <button
                            type="button"
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={clearHistory}
                            className="text-slate-500 hover:text-rose-400 flex items-center space-x-0.5 transition cursor-pointer"
                          >
                            <Trash2 className="h-2.5 w-2.5" />
                            <span>清空全部</span>
                          </button>
                        )}
                      </div>
                      <div className="grid grid-cols-1 gap-1 mt-1">
                        {matchedHistory.map((item, idx) => {
                          const isSelected = activeSuggestionIdx === idx;
                          return (
                            <div
                              key={idx}
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                setIsSearchFocused(false);
                                setActiveSuggestionIdx(null);
                                handleSearch(item);
                              }}
                              className={`group flex items-center justify-between px-3 py-2 rounded-xl text-xs cursor-pointer transition border ${
                                isSelected
                                  ? 'bg-indigo-600/35 border-indigo-500/60 text-white font-medium shadow-sm'
                                  : 'hover:bg-indigo-600/20 text-slate-200 border-transparent hover:border-indigo-500/30'
                              }`}
                            >
                              <div className="flex items-center space-x-2 truncate">
                                <Clock
                                  className={`h-3.5 w-3.5 shrink-0 ${
                                    isSelected ? 'text-indigo-300' : 'text-slate-500 group-hover:text-indigo-400'
                                  }`}
                                />
                                <span className="truncate">{item}</span>
                              </div>
                              <button
                                type="button"
                                onMouseDown={(e) => e.preventDefault()}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  removeHistoryItem(item);
                                }}
                                className="opacity-0 group-hover:opacity-100 p-1 text-slate-400 hover:text-rose-400 transition cursor-pointer"
                                title="删除此条记录"
                              >
                                <X className="h-3 w-3" />
                              </button>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  )}

                  {matchedHotKeywords.length > 0 && (
                    <div className={matchedHistory.length > 0 ? 'pt-2.5 border-t border-slate-800/80' : ''}>
                      <div className="px-2.5 py-1 text-[11px] font-medium text-slate-400 flex items-center space-x-1">
                        <Flame className="h-3 w-3 text-amber-400" />
                        <span>热门推荐</span>
                      </div>
                      <div className="grid grid-cols-2 gap-1.5 mt-1">
                        {matchedHotKeywords.map((item, idx) => {
                          const suggestionIdx = matchedHistory.length + idx;
                          const isSelected = activeSuggestionIdx === suggestionIdx;
                          return (
                            <div
                              key={idx}
                              onMouseDown={(e) => e.preventDefault()}
                              onClick={() => {
                                setIsSearchFocused(false);
                                setActiveSuggestionIdx(null);
                                handleSearch(item);
                              }}
                              className={`flex items-center space-x-2 px-3 py-2 rounded-xl text-xs cursor-pointer transition truncate border ${
                                isSelected
                                  ? 'bg-indigo-600/35 border-indigo-500/60 text-white font-medium shadow-sm'
                                  : 'hover:bg-slate-800 text-slate-300 hover:text-white border-transparent hover:border-slate-700/60'
                              }`}
                            >
                              <Search
                                className={`h-3 w-3 shrink-0 ${
                                  isSelected ? 'text-indigo-300' : 'text-slate-500'
                                }`}
                              />
                              <span className="truncate">{item}</span>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  )}
                </div>

                <div className="px-3.5 py-2 bg-slate-950/70 border-t border-slate-800/60 flex items-center justify-between text-[11px] text-slate-500">
                  <span>按 Enter 键直接发起搜索</span>
                  <span>ESC 键关闭下拉建议</span>
                </div>
              </div>
            )}
          </div>

          {/* Hot Keywords */}
          <div className="flex flex-wrap items-center justify-center gap-2 pt-2 text-xs text-slate-400">
            <span className="inline-flex items-center space-x-1 text-amber-400/90 font-medium text-xs whitespace-nowrap shrink-0">
              <Flame className="h-3.5 w-3.5 fill-amber-400/30 shrink-0" />
              <span>热门搜索:</span>
            </span>
            {HOT_KEYWORDS.map((kw, idx) => (
              <button
                key={kw}
                onClick={() => handleSearch(kw)}
                className="group/hot inline-flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-slate-950/70 hover:bg-indigo-600/20 text-slate-300 hover:text-indigo-200 transition border border-slate-800 hover:border-indigo-500/40 text-xs shadow-xs cursor-pointer whitespace-nowrap shrink-0"
              >
                {idx < 3 && <span className="text-[10px] text-amber-400 font-bold shrink-0">TOP{idx + 1}</span>}
                <span className="whitespace-nowrap">{kw}</span>
              </button>
            ))}
          </div>

          {/* Search History Chips with Smart Collapse/Expand */}
          {history.length > 0 && (
            <div className="flex flex-wrap items-center justify-center gap-1.5 pt-1 text-xs text-slate-400">
              <div className="inline-flex items-center space-x-1 text-slate-500 mr-1 text-[11px] whitespace-nowrap shrink-0">
                <History className="h-3.5 w-3.5 text-slate-400 shrink-0" />
                <span>搜索历史:</span>
              </div>
              {(showAllHistory ? history : history.slice(0, HISTORY_LIMIT)).map((h, idx) => (
                <div
                  key={idx}
                  onClick={() => handleSearch(h)}
                  className="group/tag inline-flex items-center space-x-1.5 px-3 py-1 rounded-full bg-slate-950/80 hover:bg-slate-800 text-slate-300 hover:text-white border border-slate-800 hover:border-slate-700 transition cursor-pointer text-xs whitespace-nowrap shrink-0"
                >
                  <span className="whitespace-nowrap">{h}</span>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      removeHistoryItem(h);
                    }}
                    className="opacity-40 group-hover/tag:opacity-100 hover:text-rose-400 transition ml-0.5 shrink-0"
                    title="删除此条历史"
                  >
                    &times;
                  </button>
                </div>
              ))}
              {history.length > HISTORY_LIMIT && (
                <button
                  type="button"
                  onClick={() => setShowAllHistory((prev) => !prev)}
                  className="px-2.5 py-1 rounded-full bg-indigo-500/10 hover:bg-indigo-500/20 text-indigo-300 hover:text-indigo-200 border border-indigo-500/30 text-[11px] font-medium transition inline-flex items-center space-x-0.5 cursor-pointer whitespace-nowrap shrink-0"
                  title={showAllHistory ? '折叠历史标签' : '查看全部历史标签'}
                >
                  <span>{showAllHistory ? '收起 ▴' : `更多 (${history.length - HISTORY_LIMIT}) ▾`}</span>
                </button>
              )}
              <button
                type="button"
                onClick={clearHistory}
                className="ml-1 px-2 py-0.5 rounded text-[11px] text-slate-500 hover:text-rose-400 hover:bg-rose-500/10 transition inline-flex items-center space-x-1 cursor-pointer whitespace-nowrap shrink-0"
                title="清空所有历史"
              >
                <Trash2 className="h-3 w-3 shrink-0" />
                <span>清空</span>
              </button>
            </div>
          )}
        </div>
      </div>

      {/* Global Detail Loading Overlay */}
      {detailLoading && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 backdrop-blur-xs">
          <div className="bg-slate-900 border border-slate-800 px-6 py-4 rounded-2xl shadow-xl flex items-center space-x-3">
            <Loader2 className="h-5 w-5 text-indigo-400 animate-spin" />
            <span className="text-sm text-slate-200">正在解析多源播放分片与清晰度...</span>
          </div>
        </div>
      )}

      {/* Filter and Control Bar */}
      {(results.length > 0 || favorites.length > 0 || watchHistoryList.length > 0 || user) && (
        <div className="bg-slate-900 border border-slate-800 p-4 rounded-2xl space-y-3 shadow-lg shadow-black/20">
          <div className="flex flex-col lg:flex-row items-stretch lg:items-center justify-between gap-3 text-xs">
            {/* Category Pills & Favorites */}
            <div className="flex items-center space-x-1.5 overflow-x-auto pb-1">
              <Filter className="h-3.5 w-3.5 text-slate-500 shrink-0" />
              {CATEGORIES.map((cat) => (
                <button
                  key={cat}
                  onClick={() => {
                    setSelectedCategory(cat);
                    setCurrentPage(1);
                  }}
                  className={`px-3 py-1.5 rounded-lg font-medium transition whitespace-nowrap shrink-0 ${
                    selectedCategory === cat
                      ? 'bg-indigo-600 text-white'
                      : 'bg-slate-950 border border-slate-800 text-slate-400 hover:text-slate-200'
                  }`}
                >
                  {cat}
                </button>
              ))}
              <button
                onClick={() => {
                  setSelectedCategory('我的追剧');
                  setCurrentPage(1);
                }}
                className={`flex items-center space-x-1 px-3 py-1.5 rounded-lg font-medium transition whitespace-nowrap shrink-0 cursor-pointer ${
                  selectedCategory === '我的追剧'
                    ? 'bg-amber-600 text-white shadow-xs'
                    : 'bg-slate-950 border border-slate-800 text-slate-400 hover:text-amber-300'
                }`}
              >
                <Bookmark className="h-3.5 w-3.5" />
                <span>我的追剧 ({favorites.length})</span>
              </button>
              <button
                onClick={() => {
                  setSelectedCategory('观看历史');
                  setCurrentPage(1);
                  fetchWatchHistory();
                }}
                className={`flex items-center space-x-1 px-3 py-1.5 rounded-lg font-medium transition whitespace-nowrap shrink-0 cursor-pointer ${
                  selectedCategory === '观看历史'
                    ? 'bg-indigo-600 text-white shadow-xs'
                    : 'bg-slate-950 border border-slate-800 text-slate-400 hover:text-indigo-300'
                }`}
              >
                <History className="h-3.5 w-3.5" />
                <span>观看历史 {user && watchHistoryList.length > 0 ? `(${watchHistoryList.length})` : ''}</span>
              </button>
            </div>

            {/* Year, Source & Sorting Filters */}
            {selectedCategory !== '观看历史' && (
            <div className="flex flex-wrap items-center gap-2.5">
              {/* Source Site Dropdown */}
              {availableSourcesList.length > 0 && selectedCategory !== '我的追剧' && (
                <div className="flex items-center space-x-1.5 bg-slate-950 px-2.5 py-1.5 rounded-xl border border-slate-800">
                  <Server className="h-3.5 w-3.5 text-slate-500 shrink-0" />
                  <select
                    value={selectedSourceFilter}
                    onChange={(e) => {
                      setSelectedSourceFilter(e.target.value);
                      setCurrentPage(1);
                    }}
                    className="bg-transparent border-none text-slate-300 focus:outline-none text-xs cursor-pointer max-w-[130px] truncate"
                  >
                    <option value="全部来源" className="bg-slate-900 text-slate-200">
                      全部采集站点
                    </option>
                    {availableSourcesList.map((srcName) => (
                      <option key={srcName} value={srcName} className="bg-slate-900 text-slate-200">
                        {srcName}
                      </option>
                    ))}
                  </select>
                </div>
              )}

              {/* Year Dropdown */}
              <div className="flex items-center space-x-1.5 bg-slate-950 px-2.5 py-1.5 rounded-xl border border-slate-800">
                <Calendar className="h-3.5 w-3.5 text-slate-500 shrink-0" />
                <select
                  value={selectedYear}
                  onChange={(e) => {
                    setSelectedYear(e.target.value);
                    setCurrentPage(1);
                  }}
                  className="bg-transparent border-none text-slate-300 focus:outline-none text-xs cursor-pointer"
                >
                  {YEARS.map((y) => (
                    <option key={y} value={y} className="bg-slate-900 text-slate-200">
                      {y}
                    </option>
                  ))}
                </select>
              </div>

              {/* Sort By Dropdown */}
              <div className="flex items-center space-x-1.5 bg-slate-950 px-2.5 py-1.5 rounded-xl border border-slate-800">
                <ArrowUpDown className="h-3.5 w-3.5 text-slate-500" />
                <select
                  value={sortBy}
                  onChange={(e) => {
                    setSortBy(e.target.value as SortType);
                    setCurrentPage(1);
                  }}
                  className="bg-transparent border-none text-slate-300 focus:outline-none text-xs cursor-pointer"
                >
                  <option value="default" className="bg-slate-900 text-slate-200">
                    智能默认排序
                  </option>
                  <option value="sources" className="bg-slate-900 text-slate-200">
                    按聚合源数量排序
                  </option>
                  <option value="year" className="bg-slate-900 text-slate-200">
                    按最新年份排序
                  </option>
                </select>
              </div>

              {/* Page Size Dropdown */}
              <div className="flex items-center space-x-1 text-slate-400">
                <span>每页:</span>
                <select
                  value={pageSize}
                  onChange={(e) => {
                    setPageSize(Number(e.target.value));
                    setCurrentPage(1);
                  }}
                  className="bg-slate-950 border border-slate-800 rounded-lg px-2 py-1 text-slate-300 text-xs focus:outline-none cursor-pointer"
                >
                  {[10, 15, 20, 30].map((size) => (
                    <option key={size} value={size} className="bg-slate-900">
                      {size} 条
                    </option>
                  ))}
                </select>
              </div>

              {/* Reset Filters button */}
              {(selectedCategory !== '全部' ||
                selectedYear !== '全部年份' ||
                selectedSourceFilter !== '全部来源' ||
                sortBy !== 'default') && (
                <button
                  onClick={() => {
                    setSelectedCategory('全部');
                    setSelectedYear('全部年份');
                    setSelectedSourceFilter('全部来源');
                    setSortBy('default');
                    setCurrentPage(1);
                  }}
                  className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white text-xs transition cursor-pointer border border-slate-700/60"
                  title="一键清空所有分类、年份、采集站与排序筛选"
                >
                  <RefreshCw className="h-3 w-3" />
                  <span>重置筛选</span>
                </button>
              )}
            </div>
            )}
          </div>

          {/* Stats Bar */}
          <div className="flex items-center justify-between pt-2 border-t border-slate-800/80 text-[11px] text-slate-400">
            {selectedCategory === '观看历史' ? (
              <div>
                共记录 <strong className="text-white font-semibold">{watchHistoryList.length}</strong> 部影片播放进度 · 支持跨设备云端断点续播
              </div>
            ) : (
              <div className="flex items-center space-x-2 flex-wrap gap-y-1">
                <span>
                  筛选出 <strong className="text-white font-semibold">{totalItems}</strong> 部影视 · 当前第{' '}
                  <strong className="text-indigo-400">{currentSafePage}</strong> / {totalPages} 页
                </span>
                {streamProgress && (
                  <span className="inline-flex items-center space-x-1.5 px-2 py-0.5 rounded-full bg-indigo-500/10 text-indigo-400 border border-indigo-500/30 text-[11px] font-medium">
                    <Loader2 className="h-3 w-3 animate-spin text-indigo-400" />
                    <span>正在聚合站点 ({streamProgress.finished}/{streamProgress.total}) · {streamProgress.source}</span>
                  </span>
                )}
              </div>
            )}
            <span>
              {selectedCategory === '观看历史'
                ? '每 15 秒及切集自动同步'
                : totalItems > 0
                ? '来自 70+ 个 CMS 采集站实时聚合清洗'
                : ''}
            </span>
          </div>
        </div>
      )}

      {/* Results Grid */}
      <div className="space-y-6">
        {loading && results.length === 0 ? (
          <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 gap-4">
            {Array.from({ length: 10 }).map((_, idx) => (
              <div key={idx} className="bg-slate-900/60 rounded-2xl aspect-[3/4] animate-pulse border border-slate-800" />
            ))}
          </div>
        ) : selectedCategory === '观看历史' ? (
          <WatchHistorySection
            user={user}
            watchHistoryList={watchHistoryList}
            loading={watchHistoryLoading}
            onRefresh={fetchWatchHistory}
            onPlay={handlePlayFromHistory}
            onDelete={handleDeleteWatchHistory}
            onClear={handleClearWatchHistory}
            onOpenLogin={openLoginModal}
          />
        ) : paginatedResults.length > 0 ? (
          <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 gap-5">
            {paginatedResults.map((video, idx) => (
              <VideoCard
                key={`${video.title}_${video.year || ''}_${idx}`}
                video={video}
                isFavorited={favoriteTitles.has(video.title)}
                onToggleFavorite={toggleFavorite}
                onPlay={handleOpenPlay}
                onDownload={handleOpenDownload}
                searchKeyword={trimmedKeyword}
                downloadStatus={downloadSummaryByTitle.get(video.title.trim().toLowerCase())}
              />
            ))}
          </div>
        ) : selectedCategory === '我的追剧' ? (
          <div className="py-20 text-center space-y-3 bg-slate-900/40 border border-slate-800/60 rounded-3xl">
            <Bookmark className="h-12 w-12 text-amber-500/80 mx-auto" />
            <h3 className="text-base font-medium text-slate-300">暂无收藏的追剧影视</h3>
            <p className="text-xs text-slate-500 max-w-sm mx-auto">
              在搜索结果卡片右上角点击书签图标，即可随时将喜爱的影片收录至此追剧清单。
            </p>
          </div>
        ) : hasSearched ? (
          <div className="py-20 text-center space-y-4 bg-slate-900/40 border border-slate-800/60 rounded-3xl px-4">
            <AlertCircle className="h-12 w-12 text-slate-600 mx-auto" />
            <h3 className="text-base font-medium text-slate-300">未搜索到匹配的影视资源</h3>
            <p className="text-xs text-slate-500 max-w-md mx-auto">
              {results.length > 0
                ? '当前搜索包含相关影视结果，但被当前启用的分类、年份或采集站筛选规则隐藏。'
                : '建议调整关键词，或在“采集源站点”管理页面检查是否有更多站点已被停用。'}
            </p>
            {results.length === 0 && (
              <div className="flex flex-wrap items-center justify-center gap-2 pt-2">
                {HOT_KEYWORDS.slice(0, 4).map((kw) => (
                  <button
                    key={kw}
                    type="button"
                    onClick={() => {
                      setKeyword(kw);
                      handleSearch(kw);
                    }}
                    className="px-3 py-1.5 rounded-xl bg-slate-800/80 hover:bg-indigo-600/20 hover:text-indigo-300 border border-slate-700/60 text-xs text-slate-400 transition cursor-pointer"
                  >
                    尝试热门：“{kw}”
                  </button>
                ))}
              </div>
            )}
            {(selectedCategory !== '全部' ||
              selectedYear !== '全部年份' ||
              selectedSourceFilter !== '全部来源' ||
              sortBy !== 'default') && (
              <button
                type="button"
                onClick={() => {
                  setSelectedCategory('全部');
                  setSelectedYear('全部年份');
                  setSelectedSourceFilter('全部来源');
                  setSortBy('default');
                  setCurrentPage(1);
                  info('已一键重置所有分类、年份与采集源筛选条件');
                }}
                className="inline-flex items-center space-x-1.5 px-4 py-2 rounded-xl bg-indigo-600/20 hover:bg-indigo-600 text-indigo-300 hover:text-white border border-indigo-500/30 text-xs font-semibold transition cursor-pointer"
              >
                <RefreshCw className="h-3.5 w-3.5" />
                <span>一键重置所有筛选条件</span>
              </button>
            )}
          </div>
        ) : (
          <div className="py-20 text-center space-y-3">
            <Film className="h-14 w-14 text-slate-800 mx-auto" />
            <p className="text-sm text-slate-500">输入关键词或点击上方热门标签开始采集</p>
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

            {/* Page numbers */}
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

        {/* Remote Upstream Aggregation Pagination Trigger */}
        {hasSearched && selectedCategory !== '观看历史' && selectedCategory !== '我的追剧' && results.length > 0 && (
          <div className="flex flex-col items-center justify-center pt-2 pb-2 space-y-2">
            {hasMoreUpstream ? (
              <button
                type="button"
                onClick={handleLoadMoreUpstream}
                disabled={loadingMoreUpstream || loading}
                className="inline-flex items-center space-x-2 px-5 py-2.5 rounded-xl bg-indigo-600/15 hover:bg-indigo-600/25 border border-indigo-500/30 text-indigo-300 hover:text-white text-xs font-semibold transition cursor-pointer shadow-sm hover:shadow-indigo-500/10 disabled:opacity-50"
              >
                {loadingMoreUpstream ? (
                  <>
                    <Loader2 className="w-3.5 h-3.5 animate-spin text-indigo-400" />
                    <span>正在检索采集站第 {upstreamPage + 1} 页...</span>
                  </>
                ) : (
                  <>
                    <Sparkles className="w-3.5 h-3.5 text-indigo-400" />
                    <span>深度聚合：抓取采集站第 {upstreamPage + 1} 页影视</span>
                  </>
                )}
              </button>
            ) : (
              <span className="text-[11px] text-slate-500">已检索全部采集站匹配数据</span>
            )}
          </div>
        )}
      </div>

      {/* Video Player Modal (Lazy loaded to split Hls.js bundle) */}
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
            allSources={activeVideo?.sources}
            onSwitchSource={handleSwitchSourceInModal}
            onClose={() => {
              setPlayingDetail(null);
              setActiveVideo(null);
              setPlayingInitialEp(undefined);
              if (selectedCategory === '观看历史') {
                fetchWatchHistory();
              }
            }}
            onDownloadEpisodes={(episodes) => {
              handleSubmitDownload(playingDetail.vodName, playingDetail.sourceName, episodes);
            }}
          />
        </React.Suspense>
      )}

      {/* Batch Download Modal */}
      {downloadDetail && (
        <React.Suspense fallback={null}>
          <BatchDownloadModal
            detail={downloadDetail}
            allSources={activeVideo?.sources}
            existingTasks={existingTasks}
            onSwitchSource={handleSwitchSourceInModal}
            onClose={() => {
              setDownloadDetail(null);
              setActiveVideo(null);
            }}
            onSubmit={handleSubmitDownload}
            onGoToDownloads={() => {
              setDownloadDetail(null);
              setActiveVideo(null);
              onGoToDownloads();
            }}
          />
        </React.Suspense>
      )}

      {/* Clear Watch History Confirm Modal */}
      <ConfirmModal
        isOpen={showClearHistoryConfirm}
        title="清空观看历史"
        message="确定要清空全部影视观看历史记录吗？此操作将移除所有已记录的播放进度，无法撤销。"
        confirmText="清空记录"
        type="danger"
        loading={clearingHistory}
        onConfirm={handleConfirmClearWatchHistory}
        onClose={() => {
          if (!clearingHistory) setShowClearHistoryConfirm(false);
        }}
      />
    </div>
  );
};
