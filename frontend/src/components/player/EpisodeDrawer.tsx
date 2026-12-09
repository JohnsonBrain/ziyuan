import React from 'react';
import { Tv, ArrowUpDown, X } from 'lucide-react';
import { Playlist, Episode } from '../../types';

interface EpisodeDrawerProps {
  playlists: Playlist[];
  activePlaylist?: Playlist;
  currentPlaylistIdx: number;
  onSelectPlaylist: (idx: number) => void;
  currentEpIdx: number;
  onSelectEpisode: (idx: number) => void;
  episodeSearch: string;
  setEpisodeSearch: (s: string) => void;
  episodeSortReversed: boolean;
  toggleEpisodeSort: () => void;
  activeEpisodeChunk: number;
  setActiveEpisodeChunk: (chunk: number) => void;
  episodeChunks: { chunkIdx: number; start: number; end: number; label: string }[];
  filteredEpisodes: { ep: Episode; originalIdx: number }[];
  activeEpRef: React.RefObject<HTMLButtonElement | null>;
  isMaximized: boolean;
}

export const EpisodeDrawer: React.FC<EpisodeDrawerProps> = ({
  playlists,
  activePlaylist,
  currentPlaylistIdx,
  onSelectPlaylist,
  currentEpIdx,
  onSelectEpisode,
  episodeSearch,
  setEpisodeSearch,
  episodeSortReversed,
  toggleEpisodeSort,
  activeEpisodeChunk,
  setActiveEpisodeChunk,
  episodeChunks,
  filteredEpisodes,
  activeEpRef,
  isMaximized,
}) => {
  return (
    <>
      {/* Playlist / Media source tabs (if multiple lines exist) */}
      {playlists.length > 1 && (
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2 border-b border-slate-800/80 pb-2.5 shrink-0">
          <div className="flex items-center space-x-2 text-xs text-slate-400 font-medium">
            <span>线路分集:</span>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {playlists.map((pl, idx) => {
              const isCurrentLine = idx === currentPlaylistIdx;
              return (
                <button
                  key={idx}
                  onClick={() => onSelectPlaylist(idx)}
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

      {/* Episode Buttons Grid Card */}
      <div className="bg-slate-950/40 rounded-xl border border-slate-800/70 p-3 flex-1 flex flex-col min-h-0 space-y-2.5">
        {/* Header Toolbar */}
        <div className="flex flex-col gap-2 shrink-0">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center space-x-2 min-w-0">
              <Tv className="h-4 w-4 text-emerald-400 shrink-0" />
              <span className="text-xs font-semibold text-slate-200">剧集选集</span>
              <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-slate-800 text-slate-400 font-mono shrink-0">
                共 {activePlaylist?.episodes?.length || 0} 集
              </span>
              {activePlaylist?.episodes?.[currentEpIdx] && (
                <span className="text-[11px] text-emerald-400 font-medium truncate hidden sm:inline">
                  当前: {activePlaylist.episodes[currentEpIdx].name}
                </span>
              )}
            </div>

            <div className="flex items-center space-x-1.5 shrink-0">
              {(activePlaylist?.episodes?.length || 0) > 12 && (
                <div className="relative w-24 sm:w-28 shrink-0">
                  <input
                    type="text"
                    value={episodeSearch}
                    onChange={(e) => setEpisodeSearch(e.target.value)}
                    placeholder="筛选集数..."
                    className="w-full bg-slate-900 border border-slate-700/80 rounded-lg pl-2 pr-6 py-0.5 text-xs text-slate-200 placeholder-slate-500 focus:outline-none focus:border-indigo-500"
                  />
                  {episodeSearch && (
                    <button
                      type="button"
                      onClick={() => setEpisodeSearch('')}
                      className="absolute right-1.5 top-1/2 -translate-y-1/2 text-slate-400 hover:text-white"
                      title="清空搜索"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  )}
                </div>
              )}

              <button
                type="button"
                onClick={toggleEpisodeSort}
                className="flex items-center space-x-1 px-2 py-1 rounded-lg text-xs bg-slate-900 hover:bg-slate-800 text-slate-300 hover:text-white border border-slate-700/80 hover:border-slate-600 transition cursor-pointer shrink-0"
                title={episodeSortReversed ? '当前为倒序，点击切换为正序' : '当前为正序，点击切换为倒序'}
              >
                <ArrowUpDown className="h-3 w-3 text-emerald-400" />
                <span>{episodeSortReversed ? '倒序' : '正序'}</span>
              </button>
            </div>
          </div>

          {/* Episode chunks if > 30 episodes */}
          {episodeChunks.length > 0 && (
            <div className="flex items-center space-x-1 overflow-x-auto py-1 border-t border-slate-800/60 scrollbar-thin">
              <button
                type="button"
                onClick={() => setActiveEpisodeChunk(-1)}
                className={`px-2.5 py-0.5 rounded-lg text-[11px] font-medium transition cursor-pointer shrink-0 ${
                  activeEpisodeChunk === -1
                    ? 'bg-indigo-600 text-white shadow-xs font-semibold'
                    : 'bg-slate-900 text-slate-400 hover:text-white hover:bg-slate-800'
                }`}
              >
                全部
              </button>
              {episodeChunks.map((chunk) => {
                const isChunkActive = activeEpisodeChunk === chunk.chunkIdx;
                const containsPlaying = currentEpIdx + 1 >= chunk.start && currentEpIdx + 1 <= chunk.end;
                return (
                  <button
                    key={chunk.chunkIdx}
                    type="button"
                    onClick={() => setActiveEpisodeChunk(chunk.chunkIdx)}
                    className={`relative px-2.5 py-0.5 rounded-lg text-[11px] font-medium transition cursor-pointer shrink-0 flex items-center space-x-1 border ${
                      isChunkActive
                        ? 'bg-indigo-600 border-indigo-500 text-white shadow-xs font-semibold'
                        : 'bg-slate-900 border-slate-800 text-slate-400 hover:text-white hover:bg-slate-800'
                    }`}
                  >
                    <span>{chunk.label}</span>
                    {containsPlaying && (
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-400 animate-pulse" />
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </div>

        {/* Episode Grid with Adaptive Columns & Sensible Max Width (never stretches single episode) */}
        <div
          className={`grid gap-2 p-1 overflow-y-auto scrollbar-thin ${
            isMaximized
              ? 'grid-cols-[repeat(auto-fill,minmax(72px,110px))] flex-1 min-h-[220px]'
              : 'grid-cols-[repeat(auto-fill,minmax(76px,130px))] max-h-72 sm:max-h-96'
          }`}
        >
          {filteredEpisodes.length === 0 ? (
            <div className="col-span-full py-8 text-center text-slate-500 text-xs space-y-1">
              <div>未找到匹配 "{episodeSearch}" 的分集</div>
              <button
                type="button"
                onClick={() => setEpisodeSearch('')}
                className="text-indigo-400 hover:underline cursor-pointer"
              >
                显示全部分集
              </button>
            </div>
          ) : (
            filteredEpisodes.map(({ ep, originalIdx }) => {
              const isActive = originalIdx === currentEpIdx;
              return (
                <button
                  key={originalIdx}
                  ref={isActive ? (activeEpRef as React.RefObject<HTMLButtonElement>) : null}
                  onClick={() => onSelectEpisode(originalIdx)}
                  className={`flex items-center justify-center px-2 py-2 rounded-xl text-xs font-medium border transition cursor-pointer min-w-0 max-w-[130px] relative group ${
                    isActive
                      ? 'bg-gradient-to-r from-indigo-600 to-indigo-700 border-indigo-400 text-white shadow-md shadow-indigo-600/30 ring-1 ring-indigo-400/40'
                      : 'bg-slate-900/90 border-slate-800/80 text-slate-300 hover:bg-slate-800 hover:text-white hover:border-slate-700'
                  }`}
                  title={ep.name}
                >
                  {isActive && (
                    <div className="flex items-end space-x-0.5 h-3 mr-1.5 shrink-0">
                      <span className="w-0.5 h-2.5 bg-white rounded-full animate-pulse" />
                      <span className="w-0.5 h-3.5 bg-white rounded-full animate-pulse" style={{ animationDelay: '150ms' }} />
                      <span className="w-0.5 h-2 bg-white rounded-full animate-pulse" style={{ animationDelay: '300ms' }} />
                    </div>
                  )}
                  <span className="truncate">{ep.name}</span>
                </button>
              );
            })
          )}
        </div>
      </div>
    </>
  );
};
