import React, { useState } from 'react';
import {
  Download,
  Pause,
  Play,
  Trash2,
  CheckCircle2,
  AlertTriangle,
  Layers,
  ChevronDown,
  ChevronUp,
  CheckSquare,
  Square,
  ArrowUp,
  Copy,
  Link2,
  RefreshCw,
  Folder,
  Check,
  Sparkles,
  Tv,
} from 'lucide-react';
import { DownloadTask } from '../types';
import { compareEpisodeNames } from '../utils/episode';

export interface GroupedSeries {
  title: string;
  tasks: DownloadTask[];
  totalEpisodes: number;
  completedCount: number;
  activeCount: number;
  failedCount: number;
  pausedCount: number;
  totalBytes: number;
  downloadedSegments: number;
  totalSegments: number;
  speedBytesSec: number;
  avgProgress: number;
  isAllCompleted: boolean;
  sourceNames: string[];
  latestCreatedAt: number;
}

export interface SeriesAccordionCardProps {
  group: GroupedSeries;
  isExpanded: boolean;
  selectedTaskIds: Set<string>;
  onToggleExpand: (title: string) => void;
  onToggleSelectSeries: (tasks: DownloadTask[]) => void;
  onToggleSelectTask: (taskId: string) => void;
  onPlaySeries: (tasks: DownloadTask[]) => void;
  onOpenMergeModal: () => void;
  onPauseSeries: (tasks: DownloadTask[]) => void;
  onResumeSeries: (tasks: DownloadTask[]) => void;
  onRetrySeriesFailed?: (tasks: DownloadTask[]) => void;
  onPlayTask: (task: DownloadTask) => void;
  onPauseTask: (taskId: string) => void;
  onResumeTask: (taskId: string) => void;
  onRetryTask: (taskId: string) => void;
  onSwitchSource?: (task: DownloadTask) => void;
  onTopTask: (taskId: string) => void;
  onDeleteTask: (task: DownloadTask) => void;
  onOpenFolder?: (taskId: string) => void;
  onCopyPath: (path: string) => void;
  onCopyUrl: (url: string) => void;
  calculateETA: (task: DownloadTask) => string | null;
  getVideoStreamUrl: (task: DownloadTask, forDownload?: boolean) => string;
  formatBytes: (bytes: number) => string;
  formatSpeed: (bytesSec: number) => string;
  getStatusBadge: (status: string) => React.ReactNode;
}

export const SeriesAccordionCard: React.FC<SeriesAccordionCardProps> = React.memo(({
  group,
  isExpanded,
  selectedTaskIds,
  onToggleExpand,
  onToggleSelectSeries,
  onToggleSelectTask,
  onPlaySeries,
  onOpenMergeModal,
  onPauseSeries,
  onResumeSeries,
  onRetrySeriesFailed,
  onPlayTask,
  onPauseTask,
  onResumeTask,
  onRetryTask,
  onSwitchSource,
  onTopTask,
  onDeleteTask,
  onOpenFolder,
  onCopyPath,
  onCopyUrl,
  calculateETA,
  getVideoStreamUrl,
  formatBytes,
  formatSpeed,
  getStatusBadge,
}) => {
  const allSeriesSelected =
    group.tasks.length > 0 && group.tasks.every((t) => selectedTaskIds.has(t.id));
  const someSeriesSelected = group.tasks.some((t) => selectedTaskIds.has(t.id));

  const [copiedAllLinks, setCopiedAllLinks] = useState(false);

  const getFullStreamUrl = (task: DownloadTask): string => {
    const rawUrl = getVideoStreamUrl(task);
    if (!rawUrl) return '';
    if (rawUrl.startsWith('http://') || rawUrl.startsWith('https://')) {
      return rawUrl;
    }
    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    return `${origin}${rawUrl.startsWith('/') ? '' : '/'}${rawUrl}`;
  };

  const handleExportM3U = (e: React.MouseEvent) => {
    e.stopPropagation();
    const completedTasks = group.tasks.filter((t) => t.status === 'completed');
    if (completedTasks.length === 0) return;

    // Natural sort by episode number or name
    const sorted = [...completedTasks].sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    const validItems = sorted
      .map((task) => ({ task, fullUrl: getFullStreamUrl(task) }))
      .filter((item) => Boolean(item.fullUrl));

    if (validItems.length === 0) return;

    let m3u = '#EXTM3U\n#EXT-X-VERSION:3\n';
    validItems.forEach(({ task, fullUrl }) => {
      const epLabel = task.episode ? `${group.title} - ${task.episode}` : group.title;
      m3u += `#EXTINF:-1,${epLabel}\n${fullUrl}\n`;
    });

    const blob = new Blob([m3u], { type: 'audio/x-mpegurl;charset=utf-8' });
    const blobUrl = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = blobUrl;
    const safeTitle = (group.title || '播放列表').replace(/[:*?"<>|\\/]/g, '_').trim() || '播放列表';
    a.download = `${safeTitle}_播放列表.m3u`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    // Give the browser time to pick up the blob before the URL becomes invalid.
    setTimeout(() => URL.revokeObjectURL(blobUrl), 60000);
  };

  const handleCopyAllLinks = async (e: React.MouseEvent) => {
    e.stopPropagation();
    const completedTasks = group.tasks.filter((t) => t.status === 'completed');
    if (completedTasks.length === 0) return;

    const sorted = [...completedTasks].sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    const validItems = sorted
      .map((t) => ({ task: t, fullUrl: getFullStreamUrl(t) }))
      .filter((item) => Boolean(item.fullUrl));

    if (validItems.length === 0) return;

    const lines = validItems.map(({ task: t, fullUrl }) => {
      return `${t.episode ? `${group.title} - ${t.episode}` : group.title}: ${fullUrl}`;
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
      setCopiedAllLinks(true);
      setTimeout(() => setCopiedAllLinks(false), 2000);
    } catch {
      // Fallback in case both clipboard and execCommand fail
    }
  };

  return (
    <div className="bg-slate-900 border border-slate-800 rounded-2xl overflow-hidden hover:border-slate-700 transition shadow-lg shadow-black/20">
      {/* Series Header Card */}
      <div className="p-4 sm:p-5 space-y-3.5 bg-slate-900/90">
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
          <div className="flex items-center space-x-3 min-w-0">
            {/* Checkbox */}
            <button
              onClick={() => onToggleSelectSeries(group.tasks)}
              className="p-1 -ml-1 text-slate-500 hover:text-indigo-400 transition shrink-0 cursor-pointer"
              title={allSeriesSelected ? '取消勾选整剧' : '勾选整部剧集'}
            >
              {allSeriesSelected ? (
                <CheckSquare className="h-4 w-4 text-indigo-400" />
              ) : someSeriesSelected ? (
                <div className="h-4 w-4 rounded border border-indigo-400 bg-indigo-500/20 flex items-center justify-center">
                  <div className="h-1.5 w-1.5 bg-indigo-400 rounded-sm" />
                </div>
              ) : (
                <Square className="h-4 w-4 text-slate-600 hover:text-slate-400" />
              )}
            </button>

            {/* Title & Badge */}
            <div
              onClick={() => onToggleExpand(group.title)}
              className="cursor-pointer group flex items-center space-x-2.5 flex-wrap min-w-0"
            >
              <span className="font-bold text-base text-white group-hover:text-indigo-300 transition truncate max-w-xs sm:max-w-md">
                {group.title}
              </span>
              <span className="text-xs px-2 py-0.5 rounded-md bg-indigo-500/10 text-indigo-300 border border-indigo-500/20 font-medium shrink-0">
                共 {group.totalEpisodes} 集
              </span>
              {group.isAllCompleted ? (
                <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-indigo-500/10 text-indigo-400 border border-indigo-500/30 shrink-0">
                  <CheckCircle2 className="h-3 w-3" />
                  <span>全部已完成 ({group.completedCount}/{group.totalEpisodes})</span>
                </span>
              ) : group.activeCount > 0 ? (
                <span className="flex items-center space-x-1.5 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/30 shrink-0">
                  <span className="h-1.5 w-1.5 rounded-full bg-emerald-400 animate-ping" />
                  <span>下载中 ({group.activeCount} 集)</span>
                </span>
              ) : group.failedCount > 0 ? (
                <span className="flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-xs font-semibold bg-rose-500/10 text-rose-400 border border-rose-500/30 shrink-0">
                  <AlertTriangle className="h-3 w-3" />
                  <span>失败 ({group.failedCount} 集)</span>
                </span>
              ) : (
                <span className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-slate-800 text-slate-400 border border-slate-700 shrink-0">
                  已暂停 ({group.pausedCount} 集)
                </span>
              )}
            </div>
          </div>

          {/* Series Action Buttons */}
          <div className="flex items-center space-x-2 shrink-0 self-end sm:self-center">
            {group.completedCount > 0 && (
              <button
                onClick={() => onPlaySeries(group.tasks)}
                className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-xs font-semibold text-white transition shadow-sm cursor-pointer"
                title="播放已下载分集"
              >
                <Play className="h-3.5 w-3.5 fill-white" />
                <span>播放全剧</span>
              </button>
            )}

            {group.completedCount >= 2 && (
              <button
                onClick={onOpenMergeModal}
                className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-violet-600/20 hover:bg-violet-600 text-violet-300 hover:text-white border border-violet-500/30 text-xs font-medium transition cursor-pointer"
                title="打开剧集合并窗口按顺序拼接"
              >
                <Layers className="h-3.5 w-3.5" />
                <span>合并</span>
              </button>
            )}

            {group.completedCount > 0 && (
              <button
                type="button"
                onClick={handleExportM3U}
                className="hidden md:flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-indigo-300 border border-slate-700/60 text-xs font-medium transition cursor-pointer"
                title="导出所有已完成分集的 M3U 播放列表文件，可直接拖入 PotPlayer / VLC / IINA / Infuse 等播放器"
              >
                <Download className="h-3.5 w-3.5" />
                <span>导出 M3U</span>
              </button>
            )}

            {group.completedCount > 0 && (
              <button
                type="button"
                onClick={handleCopyAllLinks}
                className="hidden lg:flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-indigo-300 border border-slate-700/60 text-xs font-medium transition cursor-pointer"
                title="复制所有已完成分集的完整流媒体播放地址至剪贴板"
              >
                {copiedAllLinks ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                <span>{copiedAllLinks ? '已复制' : '复制流地址'}</span>
              </button>
            )}

            {group.completedCount > 0 && onOpenFolder && (
              <button
                onClick={() => {
                  const firstCompleted =
                    group.tasks.find((t) => t.status === 'completed' && t.filePath) ||
                    group.tasks.find((t) => t.status === 'completed');
                  if (firstCompleted) onOpenFolder(firstCompleted.id);
                }}
                className="hidden sm:flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-emerald-300 border border-slate-700/60 text-xs font-medium transition cursor-pointer"
                title="在系统资源管理器中打开剧集所在目录"
              >
                <Folder className="h-3.5 w-3.5" />
                <span>打开目录</span>
              </button>
            )}

            {group.failedCount > 0 && (
              <button
                onClick={() =>
                  onRetrySeriesFailed ? onRetrySeriesFailed(group.tasks) : onResumeSeries(group.tasks)
                }
                className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-rose-500/20 hover:bg-rose-600 text-rose-300 hover:text-white border border-rose-500/30 text-xs font-medium transition cursor-pointer"
                title="一键重试该剧中所有失败的分集"
              >
                <RefreshCw className="h-3.5 w-3.5" />
                <span>重试失败 ({group.failedCount})</span>
              </button>
            )}

            {group.activeCount > 0 ? (
              <button
                onClick={() => onPauseSeries(group.tasks)}
                className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs text-slate-200 transition cursor-pointer"
                title="暂停该剧所有下载中的分集"
              >
                <Pause className="h-3.5 w-3.5" />
                <span>暂停</span>
              </button>
            ) : group.completedCount < group.totalEpisodes ? (
              <button
                onClick={() => onResumeSeries(group.tasks)}
                className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white border border-indigo-500/30 text-xs font-medium transition cursor-pointer"
                title="继续下载该剧未完成的分集"
              >
                <Play className="h-3.5 w-3.5" />
                <span>继续</span>
              </button>
            ) : null}

            <button
              onClick={() => onToggleExpand(group.title)}
              className="flex items-center space-x-1 px-2.5 py-1.5 rounded-xl bg-slate-800 hover:bg-slate-700 text-slate-300 text-xs transition cursor-pointer"
            >
              <span>{isExpanded ? '收起' : `展开 (${group.tasks.length}集)`}</span>
              {isExpanded ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
            </button>
          </div>
        </div>

        {/* Progress Bar for Group */}
        <div className="space-y-1.5">
          <div className="w-full bg-slate-950 rounded-full h-2 overflow-hidden border border-slate-800">
            <div
              className={`h-full transition-all duration-300 rounded-full ${
                group.isAllCompleted
                  ? 'bg-indigo-500'
                  : group.failedCount > 0 && group.completedCount === 0
                  ? 'bg-rose-500'
                  : 'bg-gradient-to-r from-indigo-500 to-emerald-400'
              }`}
              style={{ width: `${Math.min(100, Math.max(0, group.avgProgress))}%` }}
            />
          </div>

          <div className="flex items-center justify-between text-[11px] text-slate-400 font-mono">
            <div className="flex items-center space-x-3">
              <span>整剧平均进度: {group.avgProgress.toFixed(1)}%</span>
              <span>已完成: {group.completedCount} / {group.totalEpisodes} 集</span>
              {group.totalBytes > 0 && <span>总大小: {formatBytes(group.totalBytes)}</span>}
              {group.sourceNames.length > 0 && (
                <span className="text-slate-500">源: {group.sourceNames.join(', ')}</span>
              )}
            </div>

            <div className="font-semibold text-emerald-400">
              {group.speedBytesSec > 0 ? formatSpeed(group.speedBytesSec) : ''}
            </div>
          </div>
        </div>
      </div>

      {/* Expanded Episodes Table / Rows */}
      {isExpanded && (
        <div className="bg-slate-950/60 border-t border-slate-800/80 p-3 sm:p-4 divide-y divide-slate-800/60 space-y-2">
          {/* Expanded Episodes Header & Quick Batch Selector */}
          <div className="flex flex-wrap items-center justify-between gap-2.5 pb-2.5 text-xs text-slate-400">
            <div className="flex items-center space-x-2.5">
              <button
                type="button"
                onClick={() => onToggleSelectSeries(group.tasks)}
                className="flex items-center space-x-1.5 px-2.5 py-1 rounded-lg bg-slate-900 hover:bg-indigo-600/20 text-slate-300 hover:text-indigo-300 border border-slate-800 hover:border-indigo-500/30 text-[11px] font-medium transition cursor-pointer"
                title={allSeriesSelected ? '取消勾选本剧所有分集' : '一键勾选本剧所有分集以进行批量操作'}
              >
                {allSeriesSelected ? (
                  <CheckSquare className="h-3.5 w-3.5 text-indigo-400" />
                ) : someSeriesSelected ? (
                  <div className="h-3.5 w-3.5 rounded border border-indigo-400 bg-indigo-500/20 flex items-center justify-center">
                    <div className="h-1.5 w-1.5 bg-indigo-400 rounded-sm" />
                  </div>
                ) : (
                  <Square className="h-3.5 w-3.5 text-slate-500" />
                )}
                <span>{allSeriesSelected ? '取消全选本剧' : `全选本剧 (${group.tasks.length}集)`}</span>
              </button>

              <span className="text-[11px] text-slate-500 font-medium">
                已就绪 {group.completedCount} / {group.totalEpisodes} 集
              </span>
            </div>

            {group.completedCount > 0 && (
              <div className="flex items-center space-x-2">
                <button
                  type="button"
                  onClick={handleExportM3U}
                  className="flex items-center space-x-1 px-2.5 py-1 rounded-lg bg-slate-900 hover:bg-slate-800 text-slate-300 hover:text-indigo-300 border border-slate-800 text-[11px] font-medium transition cursor-pointer"
                  title="导出所有已完成分集的 M3U 播放列表文件 (.m3u)"
                >
                  <Download className="h-3 w-3" />
                  <span>导出 M3U</span>
                </button>
                <button
                  type="button"
                  onClick={handleCopyAllLinks}
                  className="flex items-center space-x-1 px-2.5 py-1 rounded-lg bg-slate-900 hover:bg-slate-800 text-slate-300 hover:text-indigo-300 border border-slate-800 text-[11px] font-medium transition cursor-pointer"
                  title="复制所有已完成分集的视频流地址"
                >
                  {copiedAllLinks ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  <span>{copiedAllLinks ? '已复制' : '复制流地址'}</span>
                </button>
              </div>
            )}
          </div>
          {group.tasks.map((task) => {
            const isCompleted = task.status === 'completed';
            const isDownloading = task.status === 'downloading';
            const eta = calculateETA(task);
            const streamUrl = getVideoStreamUrl(task);
            const fileName = task.filePath.split(/[\\/]/).pop() || '';

            return (
              <div key={task.id} className="pt-2.5 first:pt-0 space-y-1.5">
                <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 text-xs">
                  <div className="flex items-center space-x-2.5 min-w-0">
                    <button
                      onClick={() => onToggleSelectTask(task.id)}
                      className="p-1 -ml-1 text-slate-500 hover:text-indigo-400 transition shrink-0 cursor-pointer"
                    >
                      {selectedTaskIds.has(task.id) ? (
                        <CheckSquare className="h-3.5 w-3.5 text-indigo-400" />
                      ) : (
                        <Square className="h-3.5 w-3.5 text-slate-600 hover:text-slate-400" />
                      )}
                    </button>
                    <span className="font-semibold text-slate-200 shrink-0">{task.episode}</span>
                    {getStatusBadge(task.status)}
                    <div className="w-24 sm:w-36 bg-slate-900 rounded-full h-1.5 overflow-hidden border border-slate-800 shrink-0">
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
                    <span className="text-[11px] font-mono text-slate-400 shrink-0">
                      {task.progress.toFixed(0)}%
                    </span>
                    {task.totalBytes > 0 && (
                      <span className="text-[11px] font-mono text-slate-500 hidden md:inline">
                        {formatBytes(task.totalBytes)}
                      </span>
                    )}
                    {isDownloading && task.speedBytesSec > 0 && (
                      <span className="text-[11px] font-mono text-emerald-400 shrink-0">
                        {formatSpeed(task.speedBytesSec)}
                      </span>
                    )}
                    {eta && (
                      <span className="text-[11px] font-mono text-indigo-400 hidden lg:inline">
                        {eta}
                      </span>
                    )}
                  </div>

                  {/* Sub row actions */}
                  <div className="flex items-center space-x-1.5 shrink-0 self-end sm:self-center">
                    {isCompleted ? (
                      <>
                        <button
                          type="button"
                          onClick={() => onPlayTask(task)}
                          className="px-2 py-1 rounded-lg bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white transition flex items-center space-x-1 cursor-pointer"
                          title="播放"
                        >
                          <Play className="h-3 w-3 fill-current" />
                          <span>播放</span>
                        </button>
                        <a
                          href={getVideoStreamUrl(task, true)}
                          download={fileName}
                          className="px-2 py-1 rounded-lg bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition flex items-center space-x-1"
                          title="保存到本地"
                        >
                          <Download className="h-3 w-3" />
                          <span>保存</span>
                        </a>
                        {task.filePath && (
                          <button
                            type="button"
                            onClick={() => onCopyPath(task.filePath)}
                            className="hidden sm:inline-flex p-1 rounded-lg text-slate-400 hover:text-indigo-300 hover:bg-slate-800 transition cursor-pointer"
                            title={`复制本地物理绝对路径: ${task.filePath}`}
                          >
                            <Copy className="h-3 w-3" />
                          </button>
                        )}
                        {onOpenFolder && (
                          <button
                            type="button"
                            onClick={() => onOpenFolder(task.id)}
                            className="hidden sm:inline-flex p-1 rounded-lg text-slate-400 hover:text-emerald-300 hover:bg-slate-800 transition cursor-pointer"
                            title="在资源管理器中打开并选中该文件"
                          >
                            <Folder className="h-3 w-3" />
                          </button>
                        )}
                      </>
                    ) : isDownloading ? (
                      <button
                        type="button"
                        onClick={() => onPauseTask(task.id)}
                        className="px-2 py-1 rounded-lg bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition flex items-center space-x-1 cursor-pointer"
                      >
                        <Pause className="h-3 w-3" />
                        <span>暂停</span>
                      </button>
                    ) : (task.sourceName === '本地合并' || task.episode.includes('合并')) ? (
                      <span className="text-xs text-slate-500 py-1 px-1.5" title="合并中断或失败，请删除后重新合并">
                        需重新合并
                      </span>
                    ) : task.status === 'failed' ? (
                      <div className="flex items-center space-x-1">
                        <button
                          type="button"
                          onClick={() => onRetryTask(task.id)}
                          className="px-2 py-1 rounded-lg bg-amber-600/20 hover:bg-amber-600 text-amber-300 hover:text-white transition flex items-center space-x-1 cursor-pointer"
                          title="原线路重新尝试下载"
                        >
                          <RefreshCw className="h-3 w-3" />
                          <span>重试</span>
                        </button>
                        {onSwitchSource && (
                          <button
                            type="button"
                            onClick={() => onSwitchSource(task)}
                            className="px-2 py-1 rounded-lg bg-indigo-600/20 hover:bg-indigo-600 text-indigo-300 hover:text-white transition flex items-center space-x-1 cursor-pointer border border-indigo-500/30"
                            title="原线路失效，一键检索其他采集源换源重下"
                          >
                            <Sparkles className="h-3 w-3 text-indigo-300" />
                            <span>换源</span>
                          </button>
                        )}
                      </div>
                    ) : (
                      <button
                        type="button"
                        onClick={() => onResumeTask(task.id)}
                        className="px-2 py-1 rounded-lg bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white transition flex items-center space-x-1 cursor-pointer"
                      >
                        <Play className="h-3 w-3" />
                        <span>继续</span>
                      </button>
                    )}

                    {task.status !== 'completed' && task.status !== 'merging' && task.sourceName !== '本地合并' && !task.episode.includes('合并') && (
                      <button
                        type="button"
                        onClick={() => onTopTask(task.id)}
                        className="px-2 py-1 rounded-lg text-slate-400 hover:text-indigo-300 hover:bg-slate-800 transition flex items-center space-x-1 cursor-pointer"
                        title="置顶该任务，优先调度下载"
                      >
                        <ArrowUp className="h-3 w-3" />
                        <span>置顶</span>
                      </button>
                    )}

                    {isCompleted && (
                      <button
                        type="button"
                        onClick={() => {
                          const url = getFullStreamUrl(task);
                          if (url) {
                            navigator.clipboard.writeText(url).then(
                              () => onCopyUrl(url),
                              () => onCopyUrl(url)
                            );
                          }
                        }}
                        className="hidden sm:inline-flex p-1 rounded-lg text-slate-400 hover:text-emerald-400 hover:bg-slate-800 transition cursor-pointer"
                        title="复制局域网串流播放地址 (支持直接粘贴至 PotPlayer / VLC / Infuse 播放)"
                      >
                        <Tv className="h-3 w-3" />
                      </button>
                    )}

                    {task.sourceUrl && (
                      <button
                        type="button"
                        onClick={() => onCopyUrl(task.sourceUrl)}
                        className="hidden sm:inline-flex p-1 rounded-lg text-slate-400 hover:text-indigo-300 hover:bg-slate-800 transition cursor-pointer"
                        title="复制原始视频流地址 (M3U8/MP4)"
                      >
                        <Link2 className="h-3 w-3" />
                      </button>
                    )}

                    <button
                      type="button"
                      onClick={() => onDeleteTask(task)}
                      className="p-1.5 rounded-lg text-slate-400 hover:text-rose-400 hover:bg-rose-500/10 transition cursor-pointer"
                      title="删除任务"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>

                {task.status === 'failed' && task.errorMsg && (
                  <div className="flex items-center space-x-1.5 ml-6 px-2.5 py-1 rounded-lg bg-rose-500/10 border border-rose-500/20 text-rose-400 text-[11px] leading-tight">
                    <AlertTriangle className="h-3 w-3 shrink-0" />
                    <span className="truncate">失败详情: {task.errorMsg}</span>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
});

SeriesAccordionCard.displayName = 'SeriesAccordionCard';
