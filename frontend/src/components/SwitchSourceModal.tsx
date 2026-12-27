import { getErrorMessage } from '../utils/error';
import React, { useState, useEffect } from 'react';
import {
  X,
  Sparkles,
  Loader2,
  RefreshCw,
  Server,
  AlertCircle,
  CheckCircle2,
  Radio,
} from 'lucide-react';
import { DownloadTask, AggregatedVideo, Episode, AggregatedSource } from '../types';
import { api } from '../services/api';
import { useToast } from './Toast';
import { deduplicateSources } from '../utils/source';
import { parseEpisodeNum } from '../utils/episode';

interface SwitchSourceModalProps {
  task: DownloadTask;
  onClose: () => void;
  onSuccess: () => void;
}

const titleKey = (title: string) => title.trim().toLowerCase();

function matchEpisode(episodes: Episode[], name: string) {
  const exact = episodes.find(ep => ep.name.trim() === name.trim());
  if (exact) return exact;
  const number = parseEpisodeNum(name);
  if (number === null) return null;
  const candidates = episodes.filter(ep => parseEpisodeNum(ep.name) === number);
  // Multiple versions (e.g. upper and lower halves) require an explicit choice.
  return candidates.length === 1 ? candidates[0] : null;
}

export const SwitchSourceModal: React.FC<SwitchSourceModalProps> = props => (
  <SourcePicker key={props.task.id} {...props} />
);

const SourcePicker: React.FC<SwitchSourceModalProps> = ({
  task,
  onClose,
  onSuccess,
}) => {
  const { success, error } = useToast();

  const [loading, setLoading] = useState(true);
  const [candidateVideo, setCandidateVideo] = useState<AggregatedVideo | null>(null);
  const [selectedSource, setSelectedSource] = useState<AggregatedSource | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [allEpisodes, setAllEpisodes] = useState<Episode[]>([]);
  const [detailError, setDetailError] = useState('');
  const [retry, setRetry] = useState(0);
  const [selectedEpisode, setSelectedEpisode] = useState<Episode | null>(null);
  const [switching, setSwitching] = useState(false);
  const [showManualEpisodePicker, setShowManualEpisodePicker] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const findSources = async () => {
      setLoading(true);
      setCandidateVideo(null);
      setSelectedSource(null);
      try {
        const res = await api.searchVideos(task.title, 1, [], signal);
        if (signal.aborted) return;
        const found = res.results.find(v => titleKey(v.title) === titleKey(task.title));
        if (found) {
          const deduped: AggregatedVideo = {
            ...found,
            sources: deduplicateSources(found.sources),
          };
          setCandidateVideo(deduped);

          // Find alternative sources excluding current failed source
          const alternatives = deduped.sources.filter(
            (s) => s.sourceName !== task.sourceName
          );

          if (alternatives.length > 0) {
            // Pick lowest latency or first
            const best = [...alternatives].sort(
              (a, b) => (a.latencyMs && a.latencyMs > 0 ? a.latencyMs : 9999) -
                        (b.latencyMs && b.latencyMs > 0 ? b.latencyMs : 9999)
            )[0];
            setSelectedSource(best);
          } else if (deduped.sources.length > 0) {
            setSelectedSource(deduped.sources[0]);
          }
        }
      } catch (err) {
        if (!signal.aborted) {
          error(`搜索备用采集源失败: ${getErrorMessage(err) || err}`);
        }
      } finally {
        if (!signal.aborted) {
          setLoading(false);
        }
      }
    };

    void findSources();
    return () => controller.abort();
  }, [task.title, task.sourceName, error]);

  useEffect(() => {
    setSelectedEpisode(null);
    setAllEpisodes([]);
    setShowManualEpisodePicker(false);
    setDetailError('');
    if (!selectedSource) return;
    const controller = new AbortController();
    const { signal } = controller;
    const fetchDetail = async () => {
      setDetailLoading(true);
      try {
        const detail = await api.getVideoDetail(selectedSource.sourceId, selectedSource.vodId, signal);
        if (signal.aborted) return;
        if (!detail.vodName || titleKey(detail.vodName) !== titleKey(task.title)) {
          throw new Error('线路返回的片名与原任务不一致，请更换线路');
        }
        const episodes = (detail.playlists || []).flatMap(pl => pl.episodes || [])
          .filter(ep => ep.url.trim() && ep.name.trim());
        if (!episodes.length) throw new Error('该线路没有可用分集');
        setAllEpisodes(episodes);
        setSelectedEpisode(matchEpisode(episodes, task.episode));
      } catch (err) {
        if (!signal.aborted) setDetailError(getErrorMessage(err) || '解析分集失败');
      } finally {
        if (!signal.aborted) setDetailLoading(false);
      }
    };
    void fetchDetail();
    return () => controller.abort();
  }, [selectedSource, task.episode, task.title, retry]);

  const canSwitch = !loading && !switching && !detailLoading && !!selectedSource && !!selectedEpisode;

  // Handle Execute Switch Source
  const handleConfirmSwitch = async () => {
    if (!canSwitch || !selectedSource || !selectedEpisode) {
      error('请先选择有效的备用采集线路及对应剧集分集');
      return;
    }

    setSwitching(true);
    try {
      // Switch task source directly in backend, preserving task ID and auto-merge batch
      await api.switchTaskSource(task.id, selectedSource.sourceName, selectedEpisode.url);

      success(`已成功切换至「${selectedSource.sourceName}」并重新启动下载调度！`);
      onSuccess();
      onClose();
    } catch (err) {
      error(`换源重试失败: ${getErrorMessage(err) || err}`);
    } finally {
      setSwitching(false);
    }
  };

  // Keyboard shortcut ESC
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
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-sm p-4"
    >
      <div className="relative w-full max-w-xl bg-slate-900 border border-slate-800 rounded-2xl shadow-2xl overflow-hidden flex flex-col max-h-[90vh]">
        {/* Header */}
        <div className="flex items-center justify-between px-6 py-4 border-b border-slate-800 bg-slate-950/60">
          <div className="flex items-center space-x-2.5">
            <div className="p-2 rounded-xl bg-indigo-500/10 text-indigo-400 border border-indigo-500/20">
              <Sparkles className="h-5 w-5" />
            </div>
            <div>
              <h3 className="font-bold text-base text-white flex items-center space-x-2">
                <span>智能换源重新下载</span>
                <span className="px-2 py-0.5 rounded-full text-[10px] font-semibold bg-amber-500/10 text-amber-400 border border-amber-500/30">
                  故障自愈
                </span>
              </h3>
              <p className="text-xs text-slate-400 mt-0.5">
                原采集源异常失效时，自动匹配全网其他采集站相同分集重新调度
              </p>
            </div>
          </div>
          <button
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-400 hover:text-white hover:bg-slate-800 transition cursor-pointer"
          >
            <X className="h-5 w-5" />
          </button>
        </div>

        {/* Content */}
        <div className="p-6 overflow-y-auto space-y-5">
          {/* Failed Task Info Card */}
          <div className="p-4 rounded-xl bg-slate-950/80 border border-rose-500/20 space-y-2">
            <div className="flex items-center justify-between">
              <div className="text-xs font-semibold text-white flex items-center space-x-2">
                <span>《{task.title}》</span>
                <span className="px-1.5 py-0.5 rounded bg-indigo-500/20 text-indigo-300 font-mono text-[11px]">
                  {task.episode}
                </span>
              </div>
              <span className="px-2 py-0.5 rounded text-[10px] font-semibold bg-rose-500/10 text-rose-400 border border-rose-500/30">
                下载失败
              </span>
            </div>
            <div className="flex items-center space-x-2 text-xs text-slate-400">
              <span>原线路:</span>
              <span className="text-slate-300 font-medium line-through">{task.sourceName}</span>
            </div>
            {task.errorMsg && (
              <div className="text-[11px] text-rose-400/90 bg-rose-500/10 p-2 rounded-lg break-all font-mono">
                {task.errorMsg}
              </div>
            )}
          </div>

          {loading ? (
            <div className="py-12 text-center text-xs text-slate-400 space-y-3">
              <Loader2 className="h-6 w-6 animate-spin mx-auto text-indigo-400" />
              <p>正在跨全网 70+ CMS 采集站实时检索《{task.title}》可用备用源...</p>
            </div>
          ) : !candidateVideo || candidateVideo.sources.length === 0 ? (
            <div className="py-8 text-center text-xs text-slate-400 space-y-2">
              <AlertCircle className="h-8 w-8 mx-auto text-amber-500" />
              <p className="font-semibold text-slate-300">未能检索到该影片的其他可用聚合线路</p>
              <p className="text-slate-500 text-[11px]">建议稍后原线路重试，或在搜索页重新搜索相似片名。</p>
            </div>
          ) : (
            <div className="space-y-4">
              {/* Select Alternative Source */}
              <div className="space-y-2">
                <label className="text-xs font-semibold text-slate-300 flex items-center space-x-1.5">
                  <Server className="h-3.5 w-3.5 text-indigo-400" />
                  <span>选择要切换的目标采集源:</span>
                </label>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 max-h-48 overflow-y-auto pr-1">
                  {candidateVideo.sources.map((s) => {
                    const isSelected = selectedSource === s;
                    const isOriginalFailed = s.sourceName === task.sourceName;
                    const latency = s.latencyMs;

                    return (
                      <div
                        key={JSON.stringify([s.sourceId, s.vodId])}
                        onClick={() => !switching && setSelectedSource(s)}
                        className={`p-3 rounded-xl border text-xs cursor-pointer transition flex items-center justify-between ${
                          isSelected
                            ? 'bg-indigo-600/20 border-indigo-500 text-white shadow-sm'
                            : 'bg-slate-950/60 border-slate-800 hover:border-slate-700 text-slate-300'
                        }`}
                      >
                        <div className="space-y-0.5 min-w-0 pr-2">
                          <div className="font-semibold truncate flex items-center space-x-1.5">
                            <span className="truncate">{s.sourceName}</span>
                            {isOriginalFailed && (
                              <span className="px-1.5 py-0.2 rounded text-[10px] bg-rose-500/20 text-rose-300 shrink-0">
                                原失败站
                              </span>
                            )}
                          </div>
                          <div className="text-[10px] text-slate-500 truncate">
                            {s.vodRemarks || '全集高清'}
                          </div>
                        </div>

                        <div className="flex items-center space-x-2 shrink-0">
                          {latency !== undefined && latency > 0 ? (
                            <span
                              className={`text-[10px] font-mono px-1.5 py-0.5 rounded ${
                                latency < 400
                                  ? 'text-emerald-400 bg-emerald-500/10'
                                  : latency < 1000
                                  ? 'text-amber-400 bg-amber-500/10'
                                  : 'text-slate-400 bg-slate-800'
                              }`}
                            >
                              {latency}ms
                            </span>
                          ) : null}
                          <Radio className={`h-4 w-4 ${isSelected ? 'text-indigo-400' : 'text-slate-600'}`} />
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>

              {/* Matched Episode Resolution */}
              <div className="p-3.5 rounded-xl bg-slate-950/90 border border-slate-800 space-y-2.5">
                <div className="text-xs font-semibold text-slate-300 flex items-center justify-between">
                  <span>目标线路分集匹配:</span>
                  <div className="flex items-center space-x-2">
                    {detailLoading && (
                      <span className="text-[11px] text-indigo-400 flex items-center space-x-1">
                        <Loader2 className="h-3 w-3 animate-spin" />
                        <span>正在解析分片...</span>
                      </span>
                    )}
                    {allEpisodes.length > 0 && (
                      <button
                        type="button"
                        onClick={() => setShowManualEpisodePicker(!showManualEpisodePicker)}
                        className="text-[11px] text-indigo-400 hover:text-indigo-300 transition cursor-pointer underline"
                      >
                        {showManualEpisodePicker ? '收起分集' : (selectedEpisode ? '更换分集' : '手动选集')}
                      </button>
                    )}
                  </div>
                </div>

                {detailLoading ? (
                  <div className="py-3 text-center text-xs text-slate-500">
                    正在解析线路分集列表...
                  </div>
                ) : detailError ? (
                  <div role="alert" className="text-xs text-amber-300">
                    {detailError}
                    <button type="button" className="ml-2 underline" onClick={() => setRetry(n => n + 1)}>
                      重新解析
                    </button>
                  </div>
                ) : selectedEpisode ? (
                  <div className="flex items-center justify-between p-2.5 rounded-lg bg-emerald-950/20 border border-emerald-500/30 text-xs">
                    <div className="flex items-center space-x-2 min-w-0 pr-2">
                      <CheckCircle2 className="h-4 w-4 text-emerald-400 shrink-0" />
                      <div className="min-w-0">
                        <div className="font-semibold text-emerald-300 truncate">
                          已选分集: {selectedEpisode.name}
                        </div>
                        <div className="text-[10px] text-slate-500 font-mono truncate max-w-sm">
                          {selectedEpisode.url}
                        </div>
                      </div>
                    </div>
                    <span className="text-[10px] font-bold text-emerald-400 bg-emerald-500/10 px-2 py-0.5 rounded-full border border-emerald-500/30 shrink-0">
                      就绪
                    </span>
                  </div>
                ) : (
                  <div className="p-3 rounded-lg bg-amber-950/20 border border-amber-500/30 text-xs text-amber-300 flex items-center space-x-2">
                    <AlertCircle className="h-4 w-4 text-amber-400 shrink-0" />
                    <span>该目标源分集命名可能不一致，未能自动匹配，请在下方手动点选分集。</span>
                  </div>
                )}

                {/* Manual Episode Grid */}
                {(showManualEpisodePicker || (!selectedEpisode && allEpisodes.length > 0)) && (
                  <div className="pt-2 border-t border-slate-800/80 space-y-1.5">
                    <div className="text-[11px] text-slate-400 flex items-center justify-between">
                      <span>可选手选分集 ({allEpisodes.length} 个):</span>
                      <span className="text-[10px] text-slate-500">点击分集直接设为目标</span>
                    </div>
                    <div className="grid grid-cols-3 sm:grid-cols-4 md:grid-cols-5 gap-1.5 max-h-40 overflow-y-auto pr-1">
                      {allEpisodes.map((ep, idx) => {
                        const isEpSelected = selectedEpisode?.url === ep.url;
                        return (
                          <button
                            key={`${ep.name}_${idx}`}
                            type="button"
                            onClick={() => {
                              setSelectedEpisode(ep);
                              setShowManualEpisodePicker(false);
                            }}
                            className={`px-2 py-1.5 rounded-lg text-xs truncate transition text-center cursor-pointer border ${
                              isEpSelected
                                ? 'bg-indigo-600 border-indigo-500 text-white font-bold shadow-sm'
                                : 'bg-slate-900/90 border-slate-800 hover:border-slate-700 text-slate-300 hover:text-white'
                            }`}
                            title={ep.name}
                          >
                            {ep.name}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="px-6 py-4 border-t border-slate-800 bg-slate-950/60 flex items-center justify-end space-x-3">
          <button
            type="button"
            onClick={onClose}
            className="px-4 py-2 rounded-xl text-xs font-medium text-slate-400 hover:text-white hover:bg-slate-800 transition cursor-pointer"
          >
            取消
          </button>

          <button
            type="button"
            onClick={handleConfirmSwitch}
            disabled={!canSwitch}
            className={`inline-flex items-center space-x-1.5 px-5 py-2.5 rounded-xl text-xs font-bold text-white transition shadow-lg ${
              !canSwitch
                ? 'bg-indigo-600/40 text-slate-400 cursor-not-allowed shadow-none'
                : 'bg-indigo-600 hover:bg-indigo-500 shadow-indigo-600/30 cursor-pointer active:scale-95'
            }`}
          >
            {switching ? (
              <>
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                <span>正在重新加入队列...</span>
              </>
            ) : (
              <>
                <RefreshCw className="h-3.5 w-3.5" />
                <span>确认换源并启动下载</span>
              </>
            )}
          </button>
        </div>
      </div>
    </div>
  );
};
