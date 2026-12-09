import {
  getErrorMessage } from '../utils/error';
import React,
  { useState,
  useEffect } from 'react';
import {
  X,
  ArrowUp,
  ArrowDown,
  Film,
  Layers,
  Loader2,
  Sparkles,
  Trash2,
  RotateCcw,
  GripVertical,
  ArrowDownAZ,
  ArrowUpZA,
  ArrowLeftRight,
} from 'lucide-react';
import { DownloadTask } from '../types';
import { api } from '../services/api';
import { useToast } from './Toast';
import { compareEpisodeNames } from '../utils/episode';

interface MergeEpisodesModalProps {
  completedTasks: DownloadTask[];
  initialTitle?: string;
  onClose: () => void;
  onSuccess: () => void;
}

export const MergeEpisodesModal: React.FC<MergeEpisodesModalProps> = ({
  completedTasks,
  initialTitle,
  onClose,
  onSuccess,
}) => {
  const { success, error } = useToast();

  // Group completed tasks by title
  const titleGroups = React.useMemo(() => {
    const map = new Map<string, DownloadTask[]>();
    completedTasks.forEach((t) => {
      // Exclude already merged tasks
      if (t.sourceName === '本地合并' || t.episode.includes('合并')) return;
      const list = map.get(t.title) || [];
      list.push(t);
      map.set(t.title, list);
    });
    return map;
  }, [completedTasks]);

  const titles = Array.from(titleGroups.keys());
  const effectiveInitialTitle = initialTitle && titleGroups.has(initialTitle) ? initialTitle : (titles[0] || '');
  const [selectedTitle, setSelectedTitle] = useState<string>(effectiveInitialTitle);

  // Episodes for current selected title in customizable order
  const [orderedTasks, setOrderedTasks] = useState<DownloadTask[]>(() => {
    const initial = titleGroups.get(effectiveInitialTitle) || [];
    // Sort naturally by episode number / name initially
    return [...initial].sort((a, b) => compareEpisodeNames(a.episode, b.episode));
  });

  const [outputName, setOutputName] = useState(() => `${effectiveInitialTitle || ''} - 全集合并.mp4`);
  const [merging, setMerging] = useState(false);
  const [draggedIdx, setDraggedIdx] = useState<number | null>(null);
  const [dragOverIdx, setDragOverIdx] = useState<number | null>(null);

  const totalEstimatedBytes = React.useMemo(() => {
    return orderedTasks.reduce((acc, t) => acc + (t.totalBytes || 0), 0);
  }, [orderedTasks]);

  const formatSize = (bytes: number) => {
    if (!bytes || bytes <= 0) return '未知体积';
    if (bytes >= 1024 * 1024 * 1024) {
      return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
    }
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  };

  // When selected title changes, reset episodes and default output name
  const handleSelectTitle = (t: string) => {
    setSelectedTitle(t);
    const list = [...(titleGroups.get(t) || [])].sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    setOrderedTasks(list);
    setOutputName(`${t} - 全集合并.mp4`);
  };

  const handleSortAsc = () => {
    const list = [...orderedTasks].sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    setOrderedTasks(list);
  };

  const handleSortDesc = () => {
    const list = [...orderedTasks].sort((a, b) => compareEpisodeNames(b.episode, a.episode));
    setOrderedTasks(list);
  };

  const handleReverseOrder = () => {
    setOrderedTasks((prev) => [...prev].reverse());
  };

  const handleDragStart = (e: React.DragEvent, index: number) => {
    setDraggedIdx(index);
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', String(index));
  };

  const handleDragOver = (e: React.DragEvent, index: number) => {
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    if (dragOverIdx !== index) {
      setDragOverIdx(index);
    }
  };

  const handleDragEnd = () => {
    setDraggedIdx(null);
    setDragOverIdx(null);
  };

  const handleDrop = (e: React.DragEvent, targetIndex: number) => {
    e.preventDefault();
    if (draggedIdx === null || draggedIdx === targetIndex) {
      setDraggedIdx(null);
      setDragOverIdx(null);
      return;
    }

    const next = [...orderedTasks];
    const [moved] = next.splice(draggedIdx, 1);
    next.splice(targetIndex, 0, moved);
    setOrderedTasks(next);
    setDraggedIdx(null);
    setDragOverIdx(null);
  };

  const moveUp = (index: number) => {
    if (index <= 0) return;
    const next = [...orderedTasks];
    const temp = next[index - 1];
    next[index - 1] = next[index];
    next[index] = temp;
    setOrderedTasks(next);
  };

  const moveDown = (index: number) => {
    if (index >= orderedTasks.length - 1) return;
    const next = [...orderedTasks];
    const temp = next[index + 1];
    next[index + 1] = next[index];
    next[index] = temp;
    setOrderedTasks(next);
  };

  const removeEpisode = (index: number) => {
    if (orderedTasks.length <= 2) {
      error('合并至少需要保留 2 个分集');
      return;
    }
    const next = orderedTasks.filter((_, i) => i !== index);
    setOrderedTasks(next);
  };

  const resetEpisodes = () => {
    const initial = titleGroups.get(selectedTitle) || [];
    const list = [...initial].sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    setOrderedTasks(list);
  };

  const handleStartMerge = async () => {
    if (orderedTasks.length < 2) {
      error('该剧集至少需要 2 个已下载完成的分集才能进行合并！');
      return;
    }

    setMerging(true);
    try {
      const taskIds = orderedTasks.map((t) => t.id);
      await api.mergeEpisodes(selectedTitle, taskIds, outputName);
      success(`成功将 ${orderedTasks.length} 集合并为单个视频：${outputName}`);
      onSuccess();
      onClose();
    } catch (err) {
      error(`合并失败: ${getErrorMessage(err) || err}`);
    } finally {
      setMerging(false);
    }
  };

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

  return (
    <div
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
    >
      <div className="relative w-full max-w-2xl bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] overflow-hidden flex flex-col max-h-[88vh] scale-100 animate-in zoom-in-95 duration-200">
        {/* Header */}
        <div className="flex items-center justify-between px-6 py-4 border-b border-slate-800/80 bg-slate-950/60">
          <div>
            <h3 className="font-semibold text-lg text-white flex items-center space-x-2">
              <div className="p-1.5 rounded-xl bg-indigo-500/15 border border-indigo-500/30 text-indigo-400 shadow-sm shadow-indigo-500/20">
                <Layers className="h-4 w-4" />
              </div>
              <span className="tracking-wide">按顺序合并剧集为单个视频</span>
            </h3>
            <p className="text-xs text-slate-400 mt-1">
              自动使用 FFmpeg Concat 无损极速拼装，生成全集大文件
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
        <div className="p-6 overflow-y-auto space-y-5">
          {titles.length === 0 ? (
            <div className="text-center py-10 space-y-2 text-slate-400">
              <Film className="h-10 w-10 text-slate-600 mx-auto" />
              <p className="text-sm">暂无可供合并的已完成剧集</p>
              <p className="text-xs text-slate-500">
                请先在搜索页下载至少 2 集相同影片并等待下载完成
              </p>
            </div>
          ) : (
            <>
              {/* Select Series Title */}
              <div>
                <label className="text-xs font-semibold text-slate-300 block mb-1.5">
                  1. 选择要合并的剧集项目:
                </label>
                <div className="flex flex-wrap gap-2">
                  {titles.map((t) => {
                    const count = titleGroups.get(t)?.length || 0;
                    const isSelected = t === selectedTitle;
                    return (
                      <button
                        key={t}
                        onClick={() => handleSelectTitle(t)}
                        className={`text-xs px-3.5 py-2 rounded-xl font-medium transition border flex items-center space-x-2 ${
                          isSelected
                            ? 'bg-indigo-600 border-indigo-500 text-white shadow-md shadow-indigo-600/20'
                            : 'bg-slate-950 border-slate-800 text-slate-400 hover:text-slate-200'
                        }`}
                      >
                        <span>{t}</span>
                        <span className="px-1.5 py-0.2 rounded-full bg-black/40 text-[10px]">
                          {count} 集完成
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {/* Order Episode List */}
              <div>
                <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2 mb-1.5">
                  <div className="flex items-center space-x-2">
                    <label className="text-xs font-semibold text-slate-300">
                      2. 调整合并顺序与筛选分集:
                    </label>
                    <span className="text-[11px] px-2 py-0.5 rounded-full bg-indigo-500/10 text-indigo-300 border border-indigo-500/30 font-medium">
                      待合流共 {orderedTasks.length} 集
                      {totalEstimatedBytes > 0 && ` (预估总体积 ~${formatSize(totalEstimatedBytes)})`}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      onClick={handleSortAsc}
                      className="text-[11px] px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition cursor-pointer flex items-center space-x-1"
                      title="按集数从小到大自然排序 (第1集 -> 第N集)"
                    >
                      <ArrowDownAZ className="h-3 w-3 text-indigo-400" />
                      <span>正序</span>
                    </button>
                    <button
                      type="button"
                      onClick={handleSortDesc}
                      className="text-[11px] px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition cursor-pointer flex items-center space-x-1"
                      title="按集数从大到小倒序排序 (第N集 -> 第1集)"
                    >
                      <ArrowUpZA className="h-3 w-3 text-indigo-400" />
                      <span>倒序</span>
                    </button>
                    <button
                      type="button"
                      onClick={handleReverseOrder}
                      className="text-[11px] px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 hover:text-white transition cursor-pointer flex items-center space-x-1"
                      title="一键直接反转当前剧集上下顺序"
                    >
                      <ArrowLeftRight className="h-3 w-3 text-indigo-400" />
                      <span>反转</span>
                    </button>
                    {orderedTasks.length < (titleGroups.get(selectedTitle)?.length || 0) && (
                      <button
                        type="button"
                        onClick={resetEpisodes}
                        className="text-[11px] px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-indigo-400 hover:text-indigo-300 transition cursor-pointer flex items-center space-x-1"
                        title="恢复全部已完成分集"
                      >
                        <RotateCcw className="h-3 w-3" />
                        <span>恢复全部 ({titleGroups.get(selectedTitle)?.length} 集)</span>
                      </button>
                    )}
                    <span className="text-[11px] text-slate-500 hidden md:inline ml-1">支持直接拖拽排序</span>
                  </div>
                </div>

                <div className="bg-slate-950 border border-slate-800/80 rounded-xl divide-y divide-slate-800/60 max-h-56 overflow-y-auto">
                  {orderedTasks.map((task, idx) => (
                    <div
                      key={task.id}
                      draggable
                      onDragStart={(e) => handleDragStart(e, idx)}
                      onDragOver={(e) => handleDragOver(e, idx)}
                      onDragEnd={handleDragEnd}
                      onDrop={(e) => handleDrop(e, idx)}
                      className={`flex items-center justify-between p-2.5 transition text-xs select-none ${
                        draggedIdx === idx
                          ? 'opacity-40 bg-indigo-950/40 border-l-2 border-indigo-500'
                          : dragOverIdx === idx
                          ? 'bg-indigo-900/30 border-t-2 border-indigo-400'
                          : 'hover:bg-slate-900/60'
                      }`}
                    >
                      <div className="flex items-center space-x-2.5 min-w-0">
                        <div
                          className="text-slate-500 hover:text-slate-300 cursor-grab active:cursor-grabbing p-0.5 shrink-0"
                          title="拖动调整顺序"
                        >
                          <GripVertical className="h-3.5 w-3.5" />
                        </div>
                        <span className="font-mono text-indigo-400 font-bold w-6 text-center shrink-0">
                          #{idx + 1}
                        </span>
                        <span className="font-medium text-slate-200 shrink-0">{task.episode}</span>
                        {task.totalBytes && task.totalBytes > 0 ? (
                          <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-900 border border-slate-800 text-slate-400 shrink-0 font-mono">
                            {formatSize(task.totalBytes)}
                          </span>
                        ) : null}
                        <span className="text-[11px] text-slate-500 truncate max-w-xs">
                          {task.filePath.split(/[\\/]/).pop()}
                        </span>
                      </div>

                      <div className="flex items-center space-x-1">
                        <button
                          type="button"
                          disabled={idx === 0}
                          onClick={() => moveUp(idx)}
                          className={`p-1 rounded-md text-slate-400 hover:text-white transition ${
                            idx === 0 ? 'opacity-30 cursor-not-allowed' : 'hover:bg-slate-800 cursor-pointer'
                          }`}
                          title="上移"
                        >
                          <ArrowUp className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={idx === orderedTasks.length - 1}
                          onClick={() => moveDown(idx)}
                          className={`p-1 rounded-md text-slate-400 hover:text-white transition ${
                            idx === orderedTasks.length - 1
                              ? 'opacity-30 cursor-not-allowed'
                              : 'hover:bg-slate-800 cursor-pointer'
                          }`}
                          title="下移"
                        >
                          <ArrowDown className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => removeEpisode(idx)}
                          className="p-1 rounded-md text-slate-400 hover:text-rose-400 hover:bg-slate-800 transition cursor-pointer"
                          title="剔除此集 (不参与本次合流)"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              </div>

              {/* Output File Name */}
              <div>
                <label className="text-xs font-semibold text-slate-300 block mb-1.5">
                  3. 合并后的视频文件名 (将保存在剧集专属文件夹下):
                </label>
                <input
                  type="text"
                  value={outputName}
                  onChange={(e) => setOutputName(e.target.value)}
                  className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2 text-xs text-slate-100 font-mono focus:outline-none focus:border-indigo-500"
                />
              </div>

              {/* Actions */}
              <div className="pt-3 border-t border-slate-800/80 flex justify-end space-x-3">
                <button
                  onClick={onClose}
                  disabled={merging}
                  className="px-4 py-2 rounded-xl bg-slate-800/90 hover:bg-slate-700/80 text-slate-300 hover:text-white border border-slate-700/60 text-xs font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
                >
                  取消
                </button>
                <button
                  disabled={merging || orderedTasks.length < 2}
                  onClick={handleStartMerge}
                  className={`flex items-center space-x-2 px-5 py-2 rounded-xl text-xs font-semibold text-white transition active:scale-95 border border-indigo-500/30 cursor-pointer ${
                    merging || orderedTasks.length < 2
                      ? 'bg-indigo-600/50 cursor-not-allowed opacity-50'
                      : 'bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40'
                  }`}
                >
                  {merging ? (
                    <>
                      <Loader2 className="h-4 w-4 animate-spin" />
                      <span>正在调用 FFmpeg 合并拼接中...</span>
                    </>
                  ) : (
                    <>
                      <Sparkles className="h-4 w-4" />
                      <span>
                        开始按序合并 ({orderedTasks.length} 集
                        {totalEstimatedBytes > 0 && ` · ~${formatSize(totalEstimatedBytes)}`})
                      </span>
                    </>
                  )}
                </button>
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );
};
