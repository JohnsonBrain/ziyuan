import { getErrorMessage } from '../utils/error';
import React, { useState, useEffect, useMemo, useRef } from 'react';
import { X, Download, CheckSquare, Square, Layers, CheckCircle2, Radio, Loader2, Check, ArrowUpDown } from 'lucide-react';
import { VideoDetail, Episode, AggregatedSource, DownloadTask, TaskStatus } from '../types';
import { deduplicateSources } from '../utils/source';
import { parseEpisodeNum } from '../utils/episode';
import { parseEpisodeRangeExpression, buildEpisodeChunks } from '../utils/episodeSelection';
import { useToast } from './Toast';

const emptyEpisodes: Episode[] = [];

interface BatchDownloadModalProps {
  detail: VideoDetail;
  allSources?: AggregatedSource[];
  existingTasks?: DownloadTask[];
  onSwitchSource?: (source: AggregatedSource) => Promise<boolean>;
  onClose: () => void;
  onSubmit: (title: string, sourceName: string, episodes: Episode[], autoMerge?: boolean) => Promise<void>;
  onGoToDownloads: () => void;
}

export const BatchDownloadModal: React.FC<BatchDownloadModalProps> = props => {
  const { sourceId, sourceName, vodId, vodName } = props.detail;
  return <BatchPicker key={JSON.stringify([sourceId, sourceName, vodId, vodName])} {...props} />;
};

const BatchPicker: React.FC<BatchDownloadModalProps> = ({
  detail,
  allSources,
  existingTasks,
  onSwitchSource,
  onClose,
  onSubmit,
  onGoToDownloads,
}) => {
  const { error: toastError } = useToast();
  const [currentPlaylistIdx, setCurrentPlaylistIdx] = useState(0);
  const activePlaylist = detail?.playlists?.[currentPlaylistIdx] || detail?.playlists?.[0];

  // Map of episode name / number -> TaskStatus for the current video title (supports fuzzy numbering like "01" vs "第1集")
  const episodeStatus = useMemo(() => {
    const nameMap = new Map<string, TaskStatus>();
    const numMap = new Map<number, TaskStatus>();
    const cleanTitle = detail.vodName.trim();
    for (const t of existingTasks ?? []) {
      if (t.title.trim() === cleanTitle) {
        nameMap.set(t.episode.trim(), t.status);
        const epNum = parseEpisodeNum(t.episode);
        if (epNum !== null) {
          numMap.set(epNum, t.status);
        }
      }
    }
    return (name: string) => {
      const trimmed = name.trim();
      const status = nameMap.get(trimmed);
      if (status) return status;
      const num = parseEpisodeNum(trimmed);
      return num === null ? undefined : numMap.get(num);
    };
  }, [existingTasks, detail.vodName]);

  // A URL may be shared by multiple episodes. Position is relative to the original playlist,
  // independent of display order, and always submitted in that playlist's order.
  const episodes = activePlaylist?.episodes ?? emptyEpisodes;
  const statuses = useMemo(() => episodes.map(ep => episodeStatus(ep.name)), [episodes, episodeStatus]);
  const hasExistingEpisodes = statuses.some(Boolean);
  const unDownloaded = useMemo(() => {
    const indices = new Set<number>();
    statuses.forEach((status, i) => {
      if (!status || status === 'failed' || status === 'paused') indices.add(i);
    });
    return indices;
  }, [statuses]);
  // Refresh automatic suggestions until the first explicit user choice.
  const [manualSelection, setSelection] = useState<Set<number> | null>(null);
  const selected = manualSelection ?? unDownloaded;
  const [loading, setLoading] = useState(false);
  const [success, setSuccess] = useState(false);
  const [switchingSource, setSwitchingSource] = useState(false);
  const [switchingSourceId, setSwitchingSourceId] = useState<string | null>(null);
  const [autoMerge, setAutoMerge] = useState<boolean>(false);
  const [isReversed, setIsReversed] = useState<boolean>(false);

  const displayedIndices = useMemo(() => {
    const indices = Array.from(episodes.keys());
    return isReversed ? indices.reverse() : indices;
  }, [episodes, isReversed]);

  // Range selection states
  const [rangeStart, setRangeStart] = useState<number>(1);
  const [rangeEnd, setRangeEnd] = useState<number>(() => Math.min(10, activePlaylist?.episodes?.length || 10));
  const [rangeExpr, setRangeExpr] = useState<string>('');
  const lastClickedIndexRef = useRef<number | null>(null);

  const changePlaylist = (index: number) => {
    if (index === currentPlaylistIdx) return;
    setCurrentPlaylistIdx(index);
    setSelection(null);
    lastClickedIndexRef.current = null;
    setRangeStart(1);
    setRangeEnd(Math.min(10, detail.playlists[index].episodes.length));
    setRangeExpr('');
  };

  // ESC key to close modal
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [onClose]);

  // Generate 10-episode chunks for quick batch selection
  const episodeChunks = useMemo(
    () => buildEpisodeChunks(activePlaylist?.episodes?.length || 0),
    [activePlaylist]
  );

  const replaceSelection = (next: Set<number>) => {
    lastClickedIndexRef.current = null;
    setSelection(next);
  };

  const selectRange = (start: number, end: number, replace = false) => {
    const first = Math.max(1, Math.min(start, end));
    const last = Math.min(episodes.length, Math.max(start, end));
    const next = replace ? new Set<number>() : new Set(selected);
    for (let i = first - 1; i < last; i++) next.add(i);
    replaceSelection(next);
  };

  const applyRangeExpression = (expr: string) => {
    const positions = parseEpisodeRangeExpression(expr, episodes.length);
    if (positions.length) replaceSelection(new Set(positions.map(n => n - 1)));
  };

  const toggleSelect = (index: number, shift: boolean) => {
    const anchor = lastClickedIndexRef.current;
    lastClickedIndexRef.current = index;
    if (shift && anchor !== null) {
      const next = new Set(selected);
      for (let i = Math.min(anchor, index); i <= Math.max(anchor, index); i++) next.add(i);
      setSelection(next);
      return;
    }
    const next = new Set(selected);
    if (next.has(index)) next.delete(index);
    else next.add(index);
    setSelection(next);
  };

  const selectAll = () => replaceSelection(new Set(displayedIndices));
  const selectNone = () => replaceSelection(new Set());
  const invertSelect = () => replaceSelection(new Set(displayedIndices.filter(i => !selected.has(i))));
  const selectUnDownloaded = () => replaceSelection(new Set(unDownloaded));

  const handleStartDownload = async () => {
    if (selected.size === 0 || !activePlaylist?.episodes) return;
    const episodesToDownload = episodes.filter((_, i) => selected.has(i));
    setSelection(new Set(selected));

    setLoading(true);
    try {
      await onSubmit(detail.vodName, detail.sourceName, episodesToDownload, autoMerge && episodesToDownload.length >= 2);
      setSuccess(true);
    } catch (err) {
      if (getErrorMessage(err) === 'AUTH_REQUIRED') {
        // Guest user login modal triggered; do not show error toast or success screen
        return;
      }
      toastError(`提交下载任务失败: ${getErrorMessage(err) || err}`);
    } finally {
      setLoading(false);
    }
  };

  const uniqueSources = useMemo(() => deduplicateSources(allSources), [allSources]);

  // Find lowest latency recommended source
  const bestLatencySourceId = useMemo(() => {
    if (!uniqueSources || uniqueSources.length <= 1) return null;
    let minLat = 999999;
    let bestId: string | null = null;
    for (const s of uniqueSources) {
      if (s.latencyMs && s.latencyMs > 0 && s.latencyMs < minLat) {
        minLat = s.latencyMs;
        bestId = s.sourceId;
      }
    }
    return bestId;
  }, [uniqueSources]);

  const handleSwitchSource = async (s: AggregatedSource) => {
    const isCurrent =
      (s.sourceId === detail.sourceId && String(s.vodId) === String(detail.vodId)) ||
      (s.sourceId === detail.sourceId && (!detail.vodId || !s.vodId)) ||
      (s.sourceName === detail.sourceName && String(s.vodId) === String(detail.vodId));
    if (!onSwitchSource || isCurrent) return;
    setSwitchingSource(true);
    setSwitchingSourceId(s.sourceId);
    try {
      await onSwitchSource(s);
    } finally {
      setSwitchingSource(false);
      setSwitchingSourceId(null);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="relative w-full max-w-2xl sm:max-w-3xl bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] overflow-hidden flex flex-col max-h-[90vh] scale-100 animate-in zoom-in-95 duration-200">
        {/* Header */}
        <div className="flex items-center justify-between px-6 py-4 border-b border-slate-800/80 bg-slate-950/60">
          <div>
            <h3 className="font-semibold text-lg text-white tracking-wide">批量下载剧集</h3>
            <p className="text-xs text-slate-400 mt-0.5">
              {detail.vodName} · 当前来源: <span className="text-indigo-400 font-medium">{detail.sourceName}</span>
            </p>
          </div>
          <button
            onClick={onClose}
            className="p-1.5 rounded-xl text-slate-400 hover:text-white hover:bg-slate-800/80 transition active:scale-95 cursor-pointer"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Content */}
        <div className="p-6 overflow-y-auto space-y-4 flex-1 min-h-0">
          {success ? (
            <div className="text-center py-8 space-y-4">
              <CheckCircle2 className="h-16 w-16 text-emerald-400 mx-auto" />
              <div className="text-lg font-medium text-white">下载任务已成功提交到后台下载引擎！</div>
              <p className="text-sm text-slate-400">已将 {selected.size} 个视频分片任务加入下载调度队列</p>
              {autoMerge && selected.size >= 2 && (
                <div className="inline-flex items-center space-x-1.5 px-3 py-1.5 rounded-lg bg-indigo-950/60 border border-indigo-700/60 text-indigo-300 text-xs">
                  <span>✨ 已开启「自动合并」：所选分集全部下载完成后，将在后台自动合并为单个 MP4。</span>
                </div>
              )}
              <div className="flex items-center justify-center space-x-3 pt-3">
                <button
                  onClick={onGoToDownloads}
                  className="px-5 py-2.5 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-white text-sm font-semibold transition active:scale-95 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40 border border-indigo-500/30 cursor-pointer"
                >
                  前往下载管理中心
                </button>
                <button
                  onClick={onClose}
                  className="px-5 py-2.5 rounded-xl bg-slate-800/90 hover:bg-slate-700/80 text-slate-300 hover:text-white border border-slate-700/60 text-sm font-medium transition active:scale-95 cursor-pointer"
                >
                  继续浏览
                </button>
              </div>
            </div>
          ) : (
            <fieldset disabled={loading || switchingSource} className="min-w-0 space-y-4">
              {/* 1. Multiple Sources Selector Card */}
              {uniqueSources && uniqueSources.length > 1 && (
                <div className="bg-slate-950/60 rounded-xl border border-slate-800/80 p-3 space-y-2">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center space-x-2">
                      <Radio className="h-3.5 w-3.5 text-indigo-400 shrink-0" />
                      <span className="text-xs font-semibold text-slate-200">切换片源</span>
                      <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-slate-800 text-slate-400 font-mono">
                        {uniqueSources.length} 个源
                      </span>
                    </div>
                    <div className="flex items-center space-x-1.5 text-[11px] text-slate-400">
                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 inline-block animate-pulse" />
                      <span className="text-slate-400 truncate max-w-[150px]">{detail.sourceName}</span>
                    </div>
                  </div>

                  <div className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-1.5 max-h-28 overflow-y-auto scrollbar-thin">
                    {uniqueSources.map((s, idx) => {
                      const isCurrent =
                        (s.sourceId === detail.sourceId && String(s.vodId) === String(detail.vodId)) ||
                        (s.sourceId === detail.sourceId && (!detail.vodId || !s.vodId)) ||
                        (s.sourceName === detail.sourceName && String(s.vodId) === String(detail.vodId));
                      const isSwitchingThis = switchingSource && switchingSourceId === s.sourceId;
                      return (
                        <button
                          key={`${s.sourceId}_${s.vodId}_${idx}`}
                          type="button"
                          disabled={isCurrent || switchingSource}
                          onClick={() => handleSwitchSource(s)}
                          className={`px-2.5 py-1.5 rounded-lg text-left transition cursor-pointer flex flex-col justify-between border relative overflow-hidden group ${
                            isCurrent
                              ? 'bg-gradient-to-r from-indigo-600 to-indigo-700 border-indigo-400 text-white shadow-sm shadow-indigo-600/30'
                              : 'bg-slate-900/80 border-slate-800/80 text-slate-300 hover:bg-slate-800 hover:border-slate-700 hover:text-white'
                          }`}
                          title={`${s.sourceName} ${s.vodRemarks || ''} (${s.latencyMs ? s.latencyMs + 'ms' : '未知延迟'})`}
                        >
                          <div className="flex items-center justify-between w-full">
                            <span className="text-xs font-medium truncate">{s.sourceName}</span>
                            {isSwitchingThis ? (
                              <Loader2 className="h-3 w-3 animate-spin text-indigo-300 shrink-0 ml-1" />
                            ) : isCurrent ? (
                              <Check className="h-3 w-3 text-indigo-200 shrink-0 ml-1" />
                            ) : s.sourceId === bestLatencySourceId ? (
                              <span className="text-[9px] px-1 rounded bg-amber-400/20 text-amber-300 font-semibold border border-amber-400/30 shrink-0 ml-1">
                                ⚡优选
                              </span>
                            ) : null}
                          </div>
                          <div className="flex items-center justify-between w-full mt-0.5 text-[10px]">
                            <span className={`truncate max-w-[85px] ${isCurrent ? 'text-indigo-200' : 'text-slate-500'}`}>
                              {s.vodRemarks || '正片'}
                            </span>
                            {typeof s.latencyMs === 'number' && s.latencyMs > 0 ? (
                              <span
                                className={`font-mono shrink-0 ml-1 ${
                                  isCurrent
                                    ? 'text-white'
                                    : s.latencyMs < 300
                                    ? 'text-emerald-400'
                                    : s.latencyMs < 800
                                    ? 'text-amber-400'
                                    : 'text-slate-400'
                                }`}
                              >
                                {s.latencyMs}ms
                              </span>
                            ) : (
                              <span className={isCurrent ? 'text-indigo-200' : 'text-slate-500'}>-</span>
                            )}
                          </div>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              {/* 2. Multiple Lines Selector */}
              {detail.playlists && detail.playlists.length > 1 && (
                <div className="bg-slate-950/40 rounded-xl border border-slate-800/70 p-2.5 space-y-1.5">
                  <div className="flex items-center space-x-2">
                    <Layers className="h-3.5 w-3.5 text-violet-400 shrink-0" />
                    <span className="text-xs font-semibold text-slate-300">选择下载线路</span>
                    <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-slate-800 text-slate-400 font-mono">
                      {detail.playlists.length} 条线路
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {detail.playlists.map((pl, idx) => {
                      const isCurrentLine = currentPlaylistIdx === idx;
                      return (
                        <button
                          key={idx}
                          type="button"
                          onClick={() => {
                            changePlaylist(idx);
                          }}
                          className={`text-xs px-2.5 py-1 rounded-lg transition cursor-pointer flex items-center space-x-1.5 border ${
                            isCurrentLine
                              ? 'bg-violet-600 border-violet-500 text-white font-medium shadow-sm shadow-violet-600/30'
                              : 'bg-slate-900 border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white hover:border-slate-700'
                          }`}
                        >
                          <span>{pl.playerName || `线路 ${idx + 1}`}</span>
                          <span
                            className={`text-[10px] px-1 py-0.2 rounded font-mono ${
                              isCurrentLine ? 'bg-violet-700/70 text-violet-100' : 'bg-slate-800 text-slate-400'
                            }`}
                          >
                            {pl.episodes?.length || 0}集
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              {/* Range & Batch Quick Select Bar */}
              <div className="space-y-2 bg-slate-950/40 p-2.5 rounded-xl border border-slate-800/80 text-xs">
                {/* Status & Base Action Bar */}
                <div className="flex items-center justify-between text-slate-400">
                  <span>已选 <strong className="text-indigo-400 font-semibold">{selected.size}</strong> / {activePlaylist?.episodes?.length || 0} 集</span>
                  <div className="flex items-center space-x-2">
                    {hasExistingEpisodes && (
                      <button
                        type="button"
                        onClick={selectUnDownloaded}
                        className="flex items-center space-x-1 text-indigo-400 hover:text-indigo-200 px-2 py-1 rounded bg-indigo-950/60 border border-indigo-800/60 cursor-pointer transition"
                        title="仅勾选尚未加入队列或尚未完成的分集"
                      >
                        <span>未下载</span>
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={selectAll}
                      className="flex items-center space-x-1 hover:text-white px-2 py-1 rounded bg-slate-800/60 cursor-pointer transition"
                    >
                      <CheckSquare className="h-3.5 w-3.5" />
                      <span>全选</span>
                    </button>
                    <button
                      type="button"
                      onClick={selectNone}
                      className="flex items-center space-x-1 hover:text-white px-2 py-1 rounded bg-slate-800/60 cursor-pointer transition"
                    >
                      <Square className="h-3.5 w-3.5" />
                      <span>全不选</span>
                    </button>
                    <button
                      type="button"
                      onClick={invertSelect}
                      className="hover:text-white px-2 py-1 rounded bg-slate-800/60 cursor-pointer transition"
                    >
                      反选
                    </button>
                    <button
                      type="button"
                      onClick={() => setIsReversed((prev) => !prev)}
                      className={`flex items-center space-x-1 px-2 py-1 rounded cursor-pointer transition border ${
                        isReversed
                          ? 'bg-indigo-600/30 text-indigo-300 border-indigo-500/40'
                          : 'bg-slate-800/60 text-slate-400 hover:text-white border-transparent'
                      }`}
                      title={isReversed ? '当前为倒序展示，点击切换正序' : '当前为正序展示，点击切换倒序'}
                    >
                      <ArrowUpDown className="h-3.5 w-3.5" />
                      <span>{isReversed ? '倒序' : '正序'}</span>
                    </button>
                  </div>
                </div>

                {/* Chunk Quick Buttons (shown if more than 10 episodes) */}
                {episodeChunks.length > 0 && (
                  <div className="flex items-center space-x-1.5 pt-1 border-t border-slate-800/50">
                    <span className="text-[11px] text-slate-500 shrink-0">分卷速选:</span>
                    <div className="flex items-center space-x-1 overflow-x-auto py-0.5 scrollbar-thin">
                      {episodeChunks.map((chunk, idx) => (
                        <button
                          key={idx}
                          type="button"
                          onClick={() => selectRange(chunk.start, chunk.end, true)}
                          className="px-2 py-0.5 rounded bg-slate-800/80 hover:bg-indigo-600 hover:text-white text-slate-300 text-[11px] font-mono transition shrink-0 border border-slate-700/60 cursor-pointer"
                          title={`仅选择第 ${chunk.start} 至 ${chunk.end} 集`}
                        >
                          {chunk.label}
                        </button>
                      ))}
                    </div>
                  </div>
                )}

                {/* Custom Range & Expression Input */}
                <div className="flex flex-wrap items-center gap-1.5 pt-1 border-t border-slate-800/50 text-slate-400 text-[11px]">
                  <span className="text-slate-500 shrink-0">区间速选:</span>
                  <span>第</span>
                  <input
                    type="number"
                    min={1}
                    max={activePlaylist?.episodes?.length || 1}
                    value={rangeStart}
                    onChange={(e) => setRangeStart(parseInt(e.target.value) || 1)}
                    className="w-12 bg-slate-900 border border-slate-700 rounded px-1.5 py-0.5 text-center text-xs text-white focus:outline-none focus:border-indigo-500"
                  />
                  <span>至</span>
                  <input
                    type="number"
                    min={1}
                    max={activePlaylist?.episodes?.length || 1}
                    value={rangeEnd}
                    onChange={(e) => setRangeEnd(parseInt(e.target.value) || 1)}
                    className="w-12 bg-slate-900 border border-slate-700 rounded px-1.5 py-0.5 text-center text-xs text-white focus:outline-none focus:border-indigo-500"
                  />
                  <span>集</span>
                  <button
                    type="button"
                    onClick={() => selectRange(rangeStart, rangeEnd, false)}
                    className="px-2 py-0.5 rounded bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white border border-indigo-500/30 transition text-[11px] cursor-pointer"
                    title="追加勾选该范围"
                  >
                    追加
                  </button>
                  <button
                    type="button"
                    onClick={() => selectRange(rangeStart, rangeEnd, true)}
                    className="px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition text-[11px] cursor-pointer"
                    title="仅选中该范围，取消其他分集"
                  >
                    仅选此区间
                  </button>

                  <span className="text-slate-700 mx-1">|</span>
                  <span className="text-slate-500 shrink-0">精准表达式:</span>
                  <input
                    type="text"
                    value={rangeExpr}
                    onChange={(e) => setRangeExpr(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        applyRangeExpression(rangeExpr);
                      }
                    }}
                    placeholder="如: 1-12, 15, 20"
                    className="w-28 sm:w-32 bg-slate-900 border border-slate-700 rounded px-2 py-0.5 text-xs text-white placeholder-slate-600 focus:outline-none focus:border-indigo-500 font-mono"
                    title="输入集数表达式（如 1-10 或 1,3,5-8）后回车应用"
                  />
                  <button
                    type="button"
                    onClick={() => applyRangeExpression(rangeExpr)}
                    className="px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition text-[11px] cursor-pointer"
                    title="按表达式勾选分集"
                  >
                    应用
                  </button>

                  <span className="text-[10px] text-slate-500 hidden md:inline ml-auto">
                    支持按住 Shift 点击连选
                  </span>
                </div>
              </div>

              {/* Episode Checkbox Grid */}
              <div className="grid grid-cols-[repeat(auto-fill,minmax(110px,160px))] gap-2 max-h-80 sm:max-h-96 overflow-y-auto p-1 scrollbar-thin">
                {displayedIndices.map(idx => {
                  const ep = episodes[idx];
                  const isSelected = selected.has(idx);
                  const epStatus = statuses[idx];
                  return (
                    <button
                      key={idx}
                      onClick={(e) => toggleSelect(idx, e.shiftKey)}
                      className={`flex items-center justify-between px-2.5 py-2 rounded-lg text-xs font-medium border text-left transition select-none max-w-[170px] ${
                        isSelected
                          ? 'bg-indigo-600/20 border-indigo-500 text-indigo-300'
                          : 'bg-slate-800/40 border-slate-700/60 text-slate-400 hover:bg-slate-800 hover:text-slate-200'
                      }`}
                      title={isSelected ? `${ep.name} (已选，按住Shift点击其他集连选)` : `${ep.name} (未选，点击选中)`}
                    >
                      <div className="flex items-center space-x-1 min-w-0 flex-1 mr-1">
                        <span className="truncate">{ep.name}</span>
                        {epStatus === 'completed' && (
                          <span className="shrink-0 text-[10px] px-1 py-0.2 rounded bg-emerald-500/20 text-emerald-400 border border-emerald-500/30 font-normal">已存</span>
                        )}
                        {(epStatus === 'downloading' || epStatus === 'merging') && (
                          <span className="shrink-0 text-[10px] px-1 py-0.2 rounded bg-sky-500/20 text-sky-400 border border-sky-500/30 font-normal">下载中</span>
                        )}
                        {epStatus === 'pending' && (
                          <span className="shrink-0 text-[10px] px-1 py-0.2 rounded bg-amber-500/20 text-amber-400 border border-amber-500/30 font-normal">队列中</span>
                        )}
                      </div>
                      {isSelected ? (
                        <CheckSquare className="h-3.5 w-3.5 shrink-0 text-indigo-400 ml-0.5" />
                      ) : (
                        <Square className="h-3.5 w-3.5 shrink-0 text-slate-600 ml-0.5" />
                      )}
                    </button>
                  );
                })}
              </div>
            </fieldset>
          )}
        </div>

        {/* Footer */}
        {!success && (
          <div className="sticky bottom-0 z-20 flex flex-col sm:flex-row items-center justify-between gap-3 px-6 py-4 border-t border-slate-800/80 bg-slate-950/95 backdrop-blur-md shadow-2xl shadow-black/80">
            <div className="flex items-center space-x-3">
              {selected.size >= 2 ? (
                <label className="flex items-center space-x-2 text-xs text-slate-300 hover:text-white cursor-pointer select-none">
                  <input
                    type="checkbox"
                    disabled={loading || switchingSource}
                    checked={autoMerge}
                    onChange={(e) => setAutoMerge(e.target.checked)}
                    className="w-4 h-4 rounded border-slate-700 bg-slate-900 text-indigo-600 focus:ring-indigo-500 cursor-pointer"
                  />
                  <span>全部下载完成后自动合并为单文件 (MP4)</span>
                </label>
              ) : (
                <span className="text-xs text-slate-500">
                  分片下载由后台协程队列托管，可在下载中心随时暂停或恢复
                </span>
              )}
            </div>
            <div className="flex items-center space-x-3">
              <button
                onClick={onClose}
                className="px-4 py-2 rounded-xl text-slate-300 hover:text-white bg-slate-800/90 hover:bg-slate-700/80 border border-slate-700/60 text-xs font-medium transition active:scale-95 cursor-pointer"
              >
                取消
              </button>
              <button
                onClick={handleStartDownload}
                disabled={selected.size === 0 || loading || switchingSource}
                className={`flex items-center space-x-1.5 px-5 py-2 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-white text-xs font-semibold shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40 border border-indigo-500/30 transition active:scale-95 cursor-pointer ${
                  selected.size === 0 || loading || switchingSource ? 'opacity-50 cursor-not-allowed' : ''
                }`}
              >
                <Download className="h-4 w-4" />
                <span>{loading ? '正在提交调度...' : `开始下载 (${selected.size})`}</span>
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
