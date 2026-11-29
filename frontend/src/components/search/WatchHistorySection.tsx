import React, { useState, useMemo } from 'react';
import {
  History,
  Trash2,
  Search,
  X,
  RefreshCw,
  Film,
  Play,
  Loader2,
} from 'lucide-react';
import { WatchHistory, User } from '../../types';

interface WatchHistorySectionProps {
  user: User | null;
  watchHistoryList: WatchHistory[];
  loading: boolean;
  onRefresh: () => void;
  onPlay: (item: WatchHistory) => void;
  onDelete: (id: string, e: React.MouseEvent) => void;
  onClear: () => void;
  onOpenLogin: () => void;
}

const formatSeconds = (secs: number) => {
  if (!secs || isNaN(secs) || secs < 0) return '00:00';
  const m = Math.floor(secs / 60);
  const s = Math.floor(secs % 60);
  return `${m}:${s < 10 ? '0' : ''}${s}`;
};

const formatRelativeTime = (isoString?: string) => {
  if (!isoString) return '';
  try {
    const date = new Date(isoString);
    const now = new Date();
    const diffMs = now.getTime() - date.getTime();
    const diffSec = Math.floor(diffMs / 1000);
    if (diffSec < 60) return '刚刚';
    const diffMin = Math.floor(diffSec / 60);
    if (diffMin < 60) return `${diffMin}分钟前`;
    const diffHour = Math.floor(diffMin / 60);
    if (diffHour < 24) return `${diffHour}小时前`;
    const diffDay = Math.floor(diffHour / 24);
    if (diffDay < 7) return `${diffDay}天前`;
    return date.toLocaleDateString();
  } catch (_) {
    return isoString;
  }
};

export const WatchHistorySection: React.FC<WatchHistorySectionProps> = ({
  user,
  watchHistoryList,
  loading,
  onRefresh,
  onPlay,
  onDelete,
  onClear,
  onOpenLogin,
}) => {
  const [historyKeyword, setHistoryKeyword] = useState<string>('');

  // Deduplicate watch history by videoTitle, keeping the most recent episode record per series/drama
  const deduplicatedWatchHistory = useMemo(() => {
    const seen = new Set<string>();
    const result: WatchHistory[] = [];
    for (const item of watchHistoryList) {
      const key = (item.videoTitle || '').trim().toLowerCase();
      if (!key) continue;
      if (!seen.has(key)) {
        seen.add(key);
        result.push(item);
      }
    }
    return result;
  }, [watchHistoryList]);

  const filteredWatchHistory = useMemo(() => {
    if (!historyKeyword.trim()) return deduplicatedWatchHistory;
    const kw = historyKeyword.trim().toLowerCase();
    return deduplicatedWatchHistory.filter(
      (item) =>
        item.videoTitle.toLowerCase().includes(kw) ||
        item.episodeName.toLowerCase().includes(kw) ||
        (item.sourceName && item.sourceName.toLowerCase().includes(kw))
    );
  }, [deduplicatedWatchHistory, historyKeyword]);

  const groupedWatchHistory = useMemo(() => {
    const today: WatchHistory[] = [];
    const yesterday: WatchHistory[] = [];
    const earlier: WatchHistory[] = [];

    const now = new Date();
    const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
    const startOfYesterday = startOfToday - 24 * 60 * 60 * 1000;

    for (const item of filteredWatchHistory) {
      const t = new Date(item.updatedAt).getTime();
      if (t >= startOfToday) {
        today.push(item);
      } else if (t >= startOfYesterday) {
        yesterday.push(item);
      } else {
        earlier.push(item);
      }
    }

    const groups: { title: string; count: number; items: WatchHistory[] }[] = [];
    if (today.length > 0) groups.push({ title: '今天', count: today.length, items: today });
    if (yesterday.length > 0) groups.push({ title: '昨天', count: yesterday.length, items: yesterday });
    if (earlier.length > 0) groups.push({ title: '更早以前', count: earlier.length, items: earlier });

    return groups;
  }, [filteredWatchHistory]);

  if (loading) {
    return (
      <div className="py-20 flex flex-col items-center justify-center space-y-3">
        <Loader2 className="w-8 h-8 animate-spin text-indigo-400" />
        <span className="text-xs text-slate-400">正在同步云端观看历史...</span>
      </div>
    );
  }

  if (!user) {
    return (
      <div className="py-20 text-center space-y-4 bg-slate-900/40 border border-slate-800/60 rounded-3xl p-6 max-w-md mx-auto">
        <History className="h-12 w-12 text-indigo-400/80 mx-auto" />
        <h3 className="text-base font-semibold text-white">请先登录账号</h3>
        <p className="text-xs text-slate-400">
          登录后即可查看和跨设备同步您的云端播放历史与断点续播进度。
        </p>
        <button
          type="button"
          onClick={onOpenLogin}
          className="px-5 py-2.5 rounded-xl bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-semibold shadow-lg shadow-indigo-600/30 transition cursor-pointer"
        >
          立即登录 / 注册
        </button>
      </div>
    );
  }

  if (deduplicatedWatchHistory.length === 0) {
    return (
      <div className="py-20 text-center space-y-3 bg-slate-900/40 border border-slate-800/60 rounded-3xl">
        <History className="h-12 w-12 text-slate-600 mx-auto" />
        <h3 className="text-base font-medium text-slate-300">暂无观看历史记录</h3>
        <p className="text-xs text-slate-500 max-w-sm mx-auto">
          播放任意影视分集满 5 秒以上，系统将自动将播放进度云端备份至此，支持随时断点续播。
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      {/* Action Header for Watch History */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 pb-3 border-b border-slate-800 text-xs">
        <div className="flex items-center space-x-2 text-slate-300">
          <History className="h-4 w-4 text-indigo-400 shrink-0" />
          <span className="font-semibold text-white">我的观看历史</span>
          <span className="text-slate-500">
            （共 {deduplicatedWatchHistory.length} 部影视记录
            {historyKeyword.trim() ? ` · 筛选出 ${filteredWatchHistory.length} 部` : ''}）
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {/* Instant Search Bar */}
          <div className="relative">
            <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-slate-400 pointer-events-none" />
            <input
              type="text"
              value={historyKeyword}
              onChange={(e) => setHistoryKeyword(e.target.value)}
              placeholder="在历史中搜索片名/集数..."
              className="w-48 sm:w-56 pl-8 pr-7 py-1 rounded-xl bg-slate-900 border border-slate-700/80 text-xs text-white placeholder-slate-500 focus:outline-none focus:border-indigo-500 transition"
            />
            {historyKeyword && (
              <button
                type="button"
                onClick={() => setHistoryKeyword('')}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-slate-400 hover:text-white"
                title="清空搜索"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </div>

          <button
            type="button"
            onClick={onRefresh}
            className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-300 text-xs transition cursor-pointer"
          >
            <RefreshCw className="h-3 w-3" />
            <span>刷新</span>
          </button>
          <button
            type="button"
            onClick={onClear}
            className="flex items-center space-x-1 px-3 py-1.5 rounded-xl bg-rose-500/10 hover:bg-rose-500/20 text-rose-300 border border-rose-500/30 text-xs transition cursor-pointer"
          >
            <Trash2 className="h-3 w-3" />
            <span>清空所有历史</span>
          </button>
        </div>
      </div>

      {groupedWatchHistory.length === 0 ? (
        <div className="py-16 text-center space-y-2 bg-slate-900/30 border border-slate-800/50 rounded-2xl">
          <p className="text-xs text-slate-400">未找到包含 “{historyKeyword}” 的观看记录</p>
          <button
            type="button"
            onClick={() => setHistoryKeyword('')}
            className="text-xs text-indigo-400 hover:underline cursor-pointer"
          >
            清除搜索词
          </button>
        </div>
      ) : (
        <div className="space-y-6">
          {groupedWatchHistory.map((group) => (
            <div key={group.title} className="space-y-3">
              <div className="flex items-center space-x-2 text-xs font-semibold text-slate-300">
                <span className="w-1.5 h-1.5 rounded-full bg-indigo-500" />
                <span>{group.title}</span>
                <span className="text-slate-500 font-normal">({group.count} 部)</span>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 lg:grid-cols-4 gap-4">
                {group.items.map((item) => {
                  const progressPercent =
                    item.durationSeconds > 0
                      ? Math.min(100, Math.round((item.progressSeconds / item.durationSeconds) * 100))
                      : 0;
                  return (
                    <div
                      key={item.id}
                      onClick={() => onPlay(item)}
                      className="group relative bg-slate-900 border border-slate-800 hover:border-indigo-500/60 rounded-2xl p-3.5 transition-all duration-300 hover:shadow-xl hover:shadow-indigo-500/10 cursor-pointer flex flex-col justify-between space-y-3"
                    >
                      <div className="flex items-start space-x-3">
                        {/* Poster / Thumbnail */}
                        <div className="relative w-16 h-22 sm:w-20 sm:h-28 rounded-xl bg-slate-950 overflow-hidden shrink-0 border border-slate-800">
                          {item.poster ? (
                            <img
                              src={item.poster}
                              alt={item.videoTitle}
                              className="w-full h-full object-cover group-hover:scale-105 transition-transform duration-300"
                              loading="lazy"
                              referrerPolicy="no-referrer"
                            />
                          ) : (
                            <div className="w-full h-full flex items-center justify-center text-slate-700">
                              <Film className="h-6 w-6" />
                            </div>
                          )}
                          <div className="absolute inset-0 bg-black/40 group-hover:bg-black/10 transition-colors flex items-center justify-center">
                            <div className="w-8 h-8 rounded-full bg-indigo-600/90 text-white flex items-center justify-center opacity-80 group-hover:opacity-100 group-hover:scale-110 transition-all shadow-md">
                              <Play className="h-4 w-4 fill-white ml-0.5" />
                            </div>
                          </div>
                        </div>

                        {/* Details */}
                        <div className="flex-1 min-w-0 space-y-1.5">
                          <div className="flex items-start justify-between">
                            <h4
                              className="font-bold text-sm text-slate-100 group-hover:text-indigo-300 transition-colors truncate"
                              title={item.videoTitle}
                            >
                              {item.videoTitle}
                            </h4>
                            <button
                              type="button"
                              onClick={(e) => onDelete(item.id, e)}
                              className="text-slate-500 hover:text-rose-400 p-1 rounded-lg hover:bg-slate-800 transition -mr-1 shrink-0"
                              title="删除此条记录"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>

                          <div className="inline-flex items-center space-x-1 px-2 py-0.5 rounded-md bg-indigo-500/10 text-indigo-400 text-xs font-semibold border border-indigo-500/20">
                            <span>{item.episodeName}</span>
                          </div>

                          {item.sourceName && (
                            <p className="text-[11px] text-slate-400 truncate">
                              线路: {item.sourceName}
                            </p>
                          )}

                          <p className="text-[11px] text-slate-500">
                            观看于: {formatRelativeTime(item.updatedAt)}
                          </p>
                        </div>
                      </div>

                      {/* Progress Bar */}
                      <div className="space-y-1 pt-1 border-t border-slate-800/80">
                        <div className="flex items-center justify-between text-[11px]">
                          <span className="text-slate-400">播放进度</span>
                          <span className="font-medium text-indigo-400">
                            {progressPercent}% · {formatSeconds(item.progressSeconds)} /{' '}
                            {item.durationSeconds > 0 ? formatSeconds(item.durationSeconds) : '--:--'}
                          </span>
                        </div>
                        <div className="h-1.5 w-full bg-slate-950 rounded-full overflow-hidden">
                          <div
                            className="h-full bg-gradient-to-r from-indigo-500 to-violet-500 rounded-full transition-all duration-300"
                            style={{ width: `${progressPercent}%` }}
                          />
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
};
