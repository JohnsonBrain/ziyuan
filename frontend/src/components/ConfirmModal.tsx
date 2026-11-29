import React, { useEffect } from 'react';
import { AlertTriangle, AlertCircle, Info, X, Loader2 } from 'lucide-react';

export interface ConfirmModalProps {
  isOpen: boolean;
  title?: string;
  message: string | React.ReactNode;
  confirmText?: string;
  cancelText?: string;
  type?: 'danger' | 'warning' | 'info';
  loading?: boolean;
  onConfirm: () => void | Promise<void>;
  onClose: () => void;
}

export const ConfirmModal: React.FC<ConfirmModalProps> = ({
  isOpen,
  title = '操作确认',
  message,
  confirmText = '确定',
  cancelText = '取消',
  type = 'danger',
  loading = false,
  onConfirm,
  onClose,
}) => {
  useEffect(() => {
    if (!isOpen) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        if (!loading) onClose();
      } else if (e.key === 'Enter') {
        e.preventDefault();
        if (!loading) onConfirm();
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [isOpen, loading, onClose, onConfirm]);

  if (!isOpen) return null;

  const iconConfig = {
    danger: {
      icon: <AlertTriangle className="h-5 w-5 text-rose-400" />,
      bg: 'bg-rose-500/15 border-rose-500/30 text-rose-400 shadow-sm shadow-rose-500/20',
      btn: 'bg-gradient-to-r from-rose-600 to-red-600 hover:from-rose-500 hover:to-red-500 shadow-lg shadow-rose-600/30 hover:shadow-rose-600/40 border border-rose-500/30',
      cardRing: 'ring-1 ring-rose-500/30 shadow-[0_12px_45px_-10px_rgba(244,63,94,0.3)]',
    },
    warning: {
      icon: <AlertCircle className="h-5 w-5 text-amber-400" />,
      bg: 'bg-amber-500/15 border-amber-500/30 text-amber-400 shadow-sm shadow-amber-500/20',
      btn: 'bg-gradient-to-r from-amber-600 to-orange-600 hover:from-amber-500 hover:to-orange-500 shadow-lg shadow-amber-600/30 hover:shadow-amber-600/40 border border-amber-500/30',
      cardRing: 'ring-1 ring-amber-500/30 shadow-[0_12px_45px_-10px_rgba(245,158,11,0.3)]',
    },
    info: {
      icon: <Info className="h-5 w-5 text-indigo-400" />,
      bg: 'bg-indigo-500/15 border-indigo-500/30 text-indigo-400 shadow-sm shadow-indigo-500/20',
      btn: 'bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40 border border-indigo-500/30',
      cardRing: 'ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)]',
    },
  }[type];

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
      onClick={(e) => {
        if (e.target === e.currentTarget && !loading) {
          onClose();
        }
      }}
    >
      <div
        className={`relative w-full max-w-md bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl overflow-hidden flex flex-col scale-100 animate-in zoom-in-95 duration-200 ${iconConfig.cardRing}`}
      >
        {/* Header */}
        <div className="flex items-center justify-between px-6 py-4 border-b border-slate-800/80 bg-slate-950/60">
          <div className="flex items-center space-x-3">
            <div className={`p-2 rounded-xl border ${iconConfig.bg}`}>
              {iconConfig.icon}
            </div>
            <h3 className="font-semibold text-base text-white tracking-wide">{title}</h3>
          </div>
          <button
            onClick={onClose}
            disabled={loading}
            className="p-1.5 rounded-xl text-slate-400 hover:text-white hover:bg-slate-800/80 transition disabled:opacity-50 cursor-pointer active:scale-95"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Body */}
        <div className="px-6 py-5">
          <div className="text-sm text-slate-300 leading-relaxed font-normal">
            {message}
          </div>
        </div>

        {/* Footer */}
        <div className="flex items-center justify-end space-x-3 px-6 py-4 border-t border-slate-800/80 bg-slate-950/60">
          <button
            type="button"
            onClick={onClose}
            disabled={loading}
            className="px-4 py-2 rounded-xl text-slate-300 hover:text-white bg-slate-800/90 hover:bg-slate-700/80 border border-slate-700/60 text-xs font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
          >
            {cancelText}
          </button>
          <button
            type="button"
            onClick={onConfirm}
            disabled={loading}
            className={`flex items-center space-x-1.5 px-5 py-2 rounded-xl text-white text-xs font-semibold active:scale-95 transition cursor-pointer disabled:opacity-50 ${iconConfig.btn}`}
          >
            {loading && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            <span>{loading ? '正在处理...' : confirmText}</span>
          </button>
        </div>
      </div>
    </div>
  );
};
