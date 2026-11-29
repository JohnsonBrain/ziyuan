import React from 'react';
import { Keyboard, X } from 'lucide-react';

interface PlayerShortcutsModalProps {
  show: boolean;
  onClose: () => void;
}

export const PlayerShortcutsModal: React.FC<PlayerShortcutsModalProps> = ({ show, onClose }) => {
  if (!show) return null;

  return (
    <div
      onClick={onClose}
      className="absolute inset-0 bg-black/80 backdrop-blur-md z-50 flex items-center justify-center p-4 animate-in fade-in duration-150"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="bg-slate-900 border border-slate-700 rounded-2xl max-w-md w-full p-5 shadow-2xl space-y-4"
      >
        <div className="flex items-center justify-between border-b border-slate-800 pb-3">
          <div className="flex items-center space-x-2">
            <Keyboard className="h-5 w-5 text-indigo-400" />
            <h3 className="font-bold text-white text-sm">播放器极客快捷键一览</h3>
          </div>
          <button
            onClick={onClose}
            className="p-1 rounded-lg text-slate-400 hover:text-white transition cursor-pointer"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="grid grid-cols-2 gap-2 text-xs">
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">播放 / 暂停</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">Space</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">长按 2x 倍速试看</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-amber-300 font-mono text-[11px] border border-amber-700/50">长按 Space</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">快退 / 快进 5s</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">← / →</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">跳过片头 90s</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">Shift + →</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">音量加 / 减</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">↑ / ↓</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">弱音量放大</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">B</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">高清截屏快照</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">S</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">静音 / 恢复</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">M</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">全屏 / 退出全屏</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">F</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">画中画小窗</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">P</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">切换画面比例</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">R</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">字幕 开关 / 切换</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">C</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">自动连播开关</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">A</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">切换至下一集</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">N</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">选集抽屉浮层</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">E</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">倍速微调 ±0.1x</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">[ / ]</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">剧场模式 / 还原</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">T</kbd>
          </div>
          <div className="flex items-center justify-between p-2 rounded-xl bg-slate-950/60 border border-slate-800">
            <span className="text-slate-400">快捷键帮助</span>
            <kbd className="px-2 py-0.5 rounded bg-slate-800 text-indigo-300 font-mono text-[11px] border border-slate-700">? / H</kbd>
          </div>
        </div>

        <p className="text-[11px] text-slate-400 bg-slate-950/70 p-2.5 rounded-xl border border-slate-800 text-center leading-relaxed">
          💡 触控手势：左侧垂直滑动调节亮度；右侧垂直滑动调节音量；长按画面触发 2.0x 极速试看；双击左/右侧快退/快进 10s；双击中央暂停/全屏
        </p>
      </div>
    </div>
  );
};
