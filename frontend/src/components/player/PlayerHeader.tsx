import React from 'react';
import { Zap, Minimize2, Maximize2, X } from 'lucide-react';

interface PlayerHeaderProps {
  title: string;
  currentEpName: string;
  sourceName: string;
  autoSkipIntro: boolean;
  skipIntroSec: number;
  toggleAutoSkipIntro: () => void;
  isMaximized: boolean;
  toggleMaximized: () => void;
  onDownloadCurrentEp?: () => void;
  onClose: () => void;
}

export const PlayerHeader: React.FC<PlayerHeaderProps> = ({
  title,
  currentEpName,
  sourceName,
  autoSkipIntro,
  skipIntroSec,
  toggleAutoSkipIntro,
  isMaximized,
  toggleMaximized,
  onDownloadCurrentEp,
  onClose,
}) => {
  return (
    <div className="flex items-center justify-between px-4 sm:px-5 py-3 border-b border-slate-800 bg-slate-950/90 shrink-0">
      <div className="flex items-center space-x-3 truncate">
        <span className="font-bold text-base sm:text-lg text-white truncate">{title}</span>
        <span className="text-xs px-2.5 py-0.5 rounded-full bg-indigo-500/20 text-indigo-400 border border-indigo-500/30 font-medium shrink-0">
          {currentEpName}
        </span>
        <span className="text-xs text-slate-400 hidden sm:inline">当前源: {sourceName}</span>
      </div>

      <div className="flex items-center space-x-2">
        {/* Auto Skip Intro Toggle */}
        <button
          onClick={toggleAutoSkipIntro}
          className={`text-xs px-2.5 py-1 rounded-lg border transition flex items-center space-x-1 cursor-pointer ${
            autoSkipIntro
              ? 'bg-amber-500/20 text-amber-300 border-amber-500/40 hover:bg-amber-500/30'
              : 'bg-slate-800/80 text-slate-400 border-slate-700/80 hover:text-white hover:bg-slate-700'
          }`}
          title={`自动跳过片头 (+${skipIntroSec}秒): 点击${autoSkipIntro ? '关闭' : '开启'}`}
        >
          <Zap className={`h-3 w-3 ${autoSkipIntro ? 'fill-amber-400 text-amber-400' : ''}`} />
          <span className="hidden md:inline">自动跳片头</span>
          <span className="font-semibold">{autoSkipIntro ? '开' : '关'}</span>
        </button>

        {onDownloadCurrentEp && (
          <button
            onClick={onDownloadCurrentEp}
            className="text-xs bg-indigo-600/30 hover:bg-indigo-600 text-indigo-300 hover:text-white px-3 py-1.5 rounded-lg border border-indigo-500/40 transition cursor-pointer"
          >
            下载当前集
          </button>
        )}

        {/* Maximize / Restore Toggle */}
        <button
          onClick={toggleMaximized}
          className="p-1.5 rounded-lg text-slate-400 hover:text-white hover:bg-slate-800 transition cursor-pointer"
          title={isMaximized ? '还原标准弹窗 (快捷键: T)' : '最大化宽屏剧场 (快捷键: T)'}
        >
          {isMaximized ? <Minimize2 className="h-5 w-5 text-indigo-400" /> : <Maximize2 className="h-5 w-5" />}
        </button>

        <button
          onClick={onClose}
          className="p-1.5 rounded-lg text-slate-400 hover:text-white hover:bg-slate-800 transition cursor-pointer"
          title="关闭 (快捷键: Esc)"
        >
          <X className="h-5 w-5" />
        </button>
      </div>
    </div>
  );
};
