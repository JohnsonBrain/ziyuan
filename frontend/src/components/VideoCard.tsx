import React, { useState, useMemo } from 'react';
import { Play, Download, Film, Layers, Bookmark, CheckCircle2, ArrowDownToLine } from 'lucide-react';
import { AggregatedVideo, AggregatedSource } from '../types';
import { deduplicateSources } from '../utils/source';

export interface VideoDownloadSummary {
  total: number;
  completed: number;
  active: number;
}

const POSTER_GRADIENTS = [
  'from-indigo-950 via-slate-900 to-slate-950',
  'from-violet-950 via-slate-900 to-slate-950',
  'from-blue-950 via-slate-900 to-slate-950',
  'from-cyan-950 via-slate-900 to-slate-950',
  'from-emerald-950 via-slate-900 to-slate-950',
  'from-rose-950 via-slate-900 to-slate-950',
  'from-purple-950 via-slate-900 to-slate-950',
  'from-amber-950 via-slate-900 to-slate-950',
];

const getPosterGradient = (title: string): string => {
  let hash = 0;
  for (let i = 0; i < title.length; i++) {
    hash = (hash * 31 + title.charCodeAt(i)) >>> 0;
  }
  return POSTER_GRADIENTS[hash % POSTER_GRADIENTS.length];
};

interface VideoCardProps {
  video: AggregatedVideo;
  isFavorited?: boolean;
  onToggleFavorite?: (video: AggregatedVideo) => void;
  onPlay: (video: AggregatedVideo, source?: AggregatedSource) => void;
  onDownload: (video: AggregatedVideo, source?: AggregatedSource) => void;
  searchKeyword?: string;
  downloadStatus?: VideoDownloadSummary;
}

const renderHighlightedTitle = (title: string, keyword?: string) => {
  if (!keyword || !keyword.trim()) return title;
  const kw = keyword.trim().toLowerCase();
  const lower = title.toLowerCase();
  const index = lower.indexOf(kw);
  if (index === -1) return title;

  const parts: React.ReactNode[] = [];
  let lastIndex = 0;
  let curIndex = lower.indexOf(kw);

  while (curIndex !== -1) {
    if (curIndex > lastIndex) {
      parts.push(title.substring(lastIndex, curIndex));
    }
    parts.push(
      <mark
        key={curIndex}
        className="bg-indigo-500/25 text-indigo-300 font-semibold px-0.5 rounded"
      >
        {title.substring(curIndex, curIndex + kw.length)}
      </mark>
    );
    lastIndex = curIndex + kw.length;
    curIndex = lower.indexOf(kw, lastIndex);
  }

  if (lastIndex < title.length) {
    parts.push(title.substring(lastIndex));
  }

  return <>{parts}</>;
};

export const VideoCard: React.FC<VideoCardProps> = React.memo(({
  video,
  isFavorited = false,
  onToggleFavorite,
  onPlay,
  onDownload,
  searchKeyword,
  downloadStatus,
}) => {
  const [imgLoaded, setImgLoaded] = useState(false);
  const [imgError, setImgError] = useState(false);

  const uniqueSources = useMemo(() => deduplicateSources(video.sources), [video.sources]);

  return (
    <div className="group relative bg-slate-900 border border-slate-800/80 hover:border-indigo-500/50 rounded-2xl overflow-hidden transition-all duration-300 hover:shadow-xl hover:shadow-indigo-500/10 flex flex-col">
      {/* Poster Image Container */}
      <div className="relative aspect-[3/4] bg-slate-950 overflow-hidden cursor-pointer" onClick={() => onPlay(video)}>
        {/* Shimmer Placeholder while loading */}
        {!imgLoaded && !imgError && video.poster && (
          <div className="absolute inset-0 bg-slate-900 animate-pulse flex items-center justify-center">
            <Film className="h-8 w-8 text-slate-700 animate-pulse" />
          </div>
        )}

        {/* Poster Image */}
        {video.poster && !imgError ? (
          <img
            src={video.poster}
            alt={video.title}
            className={`w-full h-full object-cover transition-all duration-500 group-hover:scale-105 ${
              imgLoaded ? 'opacity-100' : 'opacity-0'
            }`}
            loading="lazy"
            referrerPolicy="no-referrer"
            onLoad={() => setImgLoaded(true)}
            onError={() => setImgError(true)}
          />
        ) : null}

        {/* Fallback Cinema-style Poster for Missing or Failed Posters */}
        {(!video.poster || imgError) && (
          <div
            className={`absolute inset-0 flex flex-col justify-between p-4 bg-gradient-to-b ${getPosterGradient(
              video.title
            )} select-none`}
          >
            {/* Watermark film icon */}
            <div className="flex justify-end opacity-15">
              <Film className="h-10 w-10 text-white" />
            </div>

            {/* Centered stylized monogram & title */}
            <div className="flex flex-col items-center justify-center my-auto px-2 text-center">
              <div className="w-12 h-12 rounded-2xl bg-white/10 backdrop-blur-md border border-white/15 flex items-center justify-center shadow-lg shadow-black/40 mb-2.5 group-hover:scale-110 transition-transform duration-300">
                <span className="text-lg font-bold text-white tracking-wider">
                  {video.title.slice(0, 2)}
                </span>
              </div>
              <span className="text-xs font-semibold text-slate-200 line-clamp-2 leading-relaxed">
                {video.title}
              </span>
              {video.typeName && (
                <span className="mt-1 text-[10px] text-slate-400 font-normal">
                  {video.typeName}
                </span>
              )}
            </div>

            {/* Bottom footnote */}
            <div className="w-full text-center">
              <span className="text-[10px] text-slate-500 font-medium tracking-wider">资源聚合</span>
            </div>
          </div>
        )}

        {/* Gradient Overlay */}
        <div className="absolute inset-0 bg-gradient-to-t from-slate-950 via-slate-950/20 to-transparent opacity-80 group-hover:opacity-60 transition-opacity pointer-events-none" />

        {/* Top Badges & Favorite Button */}
        <div className="absolute top-2.5 left-2.5 right-2.5 flex items-center justify-between text-[11px] font-medium z-10 pointer-events-none">
          <div className="flex items-center space-x-1.5 max-w-[70%] truncate">
            {video.typeName && (
              <span className="px-2 py-0.5 rounded-md bg-black/60 backdrop-blur-md text-slate-300 border border-white/10 shrink-0">
                {video.typeName}
              </span>
            )}
            {downloadStatus && downloadStatus.active > 0 && (
              <span
                className="px-1.5 py-0.5 rounded-md bg-sky-600/90 backdrop-blur-md text-white font-medium border border-sky-400/30 flex items-center gap-1 shadow-sm shrink-0 animate-pulse"
                title={`正在后台下载 (${downloadStatus.completed}/${downloadStatus.total})`}
              >
                <ArrowDownToLine className="h-3 w-3" />
                <span>下载中{downloadStatus.completed > 0 ? ` ${downloadStatus.completed}/${downloadStatus.total}` : ''}</span>
              </span>
            )}
            {downloadStatus && downloadStatus.active === 0 && downloadStatus.completed > 0 && (
              <span
                className={`px-1.5 py-0.5 rounded-md backdrop-blur-md text-white font-medium border flex items-center gap-1 shadow-sm shrink-0 ${
                  downloadStatus.completed >= downloadStatus.total
                    ? 'bg-emerald-600/90 border-emerald-400/30'
                    : 'bg-amber-600/90 border-amber-400/30'
                }`}
                title={`已下载 ${downloadStatus.completed}/${downloadStatus.total} 集`}
              >
                <CheckCircle2 className="h-3 w-3" />
                <span>
                  {downloadStatus.completed >= downloadStatus.total
                    ? '已下载'
                    : `已存 ${downloadStatus.completed}/${downloadStatus.total}`}
                </span>
              </span>
            )}
          </div>

          <div className="flex items-center space-x-1.5 pointer-events-auto shrink-0">
            {video.year && (
              <span className="px-2 py-0.5 rounded-md bg-indigo-600/80 backdrop-blur-md text-white font-semibold shadow-xs">
                {video.year}
              </span>
            )}
            {onToggleFavorite && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  onToggleFavorite(video);
                }}
                className="p-1.5 rounded-md bg-black/60 hover:bg-black/90 backdrop-blur-md border border-white/10 transition cursor-pointer"
                title={isFavorited ? '取消收藏' : '加入追剧收藏'}
              >
                <Bookmark
                  className={`h-3.5 w-3.5 transition-colors ${
                    isFavorited ? 'fill-amber-400 text-amber-400' : 'text-slate-300 hover:text-white'
                  }`}
                />
              </button>
            )}
          </div>
        </div>

        {/* Remarks Badge Bottom */}
        {video.remarks && (
          <div className="absolute bottom-2.5 left-2.5 right-2.5 text-xs text-indigo-200 font-medium truncate pointer-events-none">
            {video.remarks}
          </div>
        )}

        {/* Hover Quick Play Button */}
        <div className="absolute inset-0 flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity duration-200 bg-black/40">
          <button
            onClick={(e) => {
              e.stopPropagation();
              onPlay(video);
            }}
            className="h-12 w-12 rounded-full bg-indigo-600 hover:bg-indigo-500 text-white flex items-center justify-center shadow-lg shadow-indigo-600/50 transform scale-90 group-hover:scale-100 transition"
          >
            <Play className="h-5 w-5 fill-white ml-0.5" />
          </button>
        </div>
      </div>

      {/* Info Content */}
      <div className="p-4 flex-1 flex flex-col justify-between space-y-3">
        <div>
          <h3
            className="font-bold text-slate-100 group-hover:text-indigo-400 transition text-base line-clamp-1 cursor-pointer"
            onClick={() => onPlay(video)}
            title={video.title}
          >
            {renderHighlightedTitle(video.title, searchKeyword)}
          </h3>

          {video.actor && (
            <p className="text-xs text-slate-400 line-clamp-1 mt-1">
              主演: {video.actor}
            </p>
          )}
        </div>

        {/* Available Sources Tags */}
        <div className="space-y-1.5">
          <div className="flex items-center text-[11px] text-slate-400 space-x-1">
            <Layers className="h-3 w-3 text-slate-500" />
            <span>聚合源 ({uniqueSources.length}个):</span>
          </div>
          <div className="flex flex-wrap gap-1 max-h-14 overflow-hidden">
            {uniqueSources.slice(0, 4).map((s, idx) => (
              <button
                key={`${s.sourceId}_${s.vodId}_${idx}`}
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  onPlay(video, s);
                }}
                className="text-[10px] px-1.5 py-0.5 rounded bg-slate-800/90 hover:bg-indigo-600 hover:text-white text-slate-300 border border-slate-700/60 transition cursor-pointer flex items-center space-x-1"
                title={`点击使用「${s.sourceName}」直接播放 (${s.vodRemarks || '在线'}${s.latencyMs ? ` · ${s.latencyMs}ms` : ''})`}
              >
                {typeof s.latencyMs === 'number' && s.latencyMs > 0 && (
                  <span
                    className={`w-1.5 h-1.5 rounded-full ${
                      s.latencyMs < 300 ? 'bg-emerald-400' : s.latencyMs < 800 ? 'bg-amber-400' : 'bg-slate-500'
                    }`}
                  />
                )}
                <span>{s.sourceName}</span>
                {s.vodRemarks && (
                  <span className="text-[9px] text-slate-400 group-hover:text-indigo-200">
                    · {s.vodRemarks}
                  </span>
                )}
              </button>
            ))}
            {uniqueSources.length > 4 && (
              <span
                onClick={(e) => {
                  e.stopPropagation();
                  onPlay(video);
                }}
                className="text-[10px] px-1.5 py-0.5 rounded bg-slate-800/40 text-slate-400 hover:text-indigo-300 border border-slate-800 transition cursor-pointer"
                title={`还有 ${uniqueSources.length - 4} 个备用源线路，点击卡片可在播放器内自由切换`}
              >
                +{uniqueSources.length - 4}源
              </span>
            )}
          </div>
        </div>

        {/* Actions */}
        <div className="pt-2 border-t border-slate-800/80 flex items-center space-x-2">
          <button
            onClick={() => onPlay(video)}
            className="flex-1 flex items-center justify-center space-x-1.5 py-2 rounded-xl text-xs font-medium bg-slate-800 hover:bg-slate-700 text-slate-200 hover:text-white transition"
          >
            <Play className="h-3.5 w-3.5" />
            <span>播放</span>
          </button>

          <button
            onClick={() => onDownload(video)}
            className="flex-1 flex items-center justify-center space-x-1.5 py-2 rounded-xl text-xs font-medium bg-indigo-600/20 hover:bg-indigo-600 text-indigo-300 hover:text-white border border-indigo-500/30 hover:border-transparent transition"
          >
            <Download className="h-3.5 w-3.5" />
            <span>下载</span>
          </button>
        </div>
      </div>
    </div>
  );
});

VideoCard.displayName = 'VideoCard';
