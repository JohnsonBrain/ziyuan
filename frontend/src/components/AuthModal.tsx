import {
  getErrorMessage } from '../utils/error';
import React,
  { useState,
  useEffect,
  useCallback } from 'react';
import {
  X,
  Lock,
  User as UserIcon,
  Shield,
  Sparkles,
  KeyRound,
  AlertCircle,
  Loader2,
  Eye,
  EyeOff,
  RefreshCw,
  ShieldCheck,
} from 'lucide-react';
import { useAuth } from '../context/AuthContext';
import { api } from '../services/api';

export const AuthModal: React.FC = () => {
  const { showAuthModal, authModalMode, closeAuthModal, login, register } = useAuth();
  const [mode, setMode] = useState<'login' | 'register'>(authModalMode);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [showConfirmPassword, setShowConfirmPassword] = useState(false);
  const [captchaId, setCaptchaId] = useState('');
  const [captchaSvg, setCaptchaSvg] = useState('');
  const [captchaCode, setCaptchaCode] = useState('');
  const [captchaLoading, setCaptchaLoading] = useState(false);
  const [loading, setLoading] = useState(false);
  const [localError, setLocalError] = useState('');

  const fetchCaptcha = useCallback(async () => {
    setCaptchaLoading(true);
    try {
      const data = await api.getCaptcha();
      setCaptchaId(data.captchaId);
      setCaptchaSvg(data.captchaSvg);
      setCaptchaCode('');
    } catch (err) {
      console.warn('获取验证码失败:', err);
    } finally {
      setCaptchaLoading(false);
    }
  }, []);

  // Fetch captcha on modal show or mode change to login
  useEffect(() => {
    if (showAuthModal && mode === 'login') {
      fetchCaptcha();
    }
  }, [showAuthModal, mode, fetchCaptcha]);

  // Keep in sync with context when modal opens
  React.useEffect(() => {
    setMode(authModalMode);
    setLocalError('');
  }, [authModalMode, showAuthModal]);

  React.useEffect(() => {
    if (!showAuthModal) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        closeAuthModal();
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [showAuthModal, closeAuthModal]);

  if (!showAuthModal) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLocalError('');

    const cleanUser = username.trim();
    if (!cleanUser) {
      setLocalError('请输入用户名');
      return;
    }
    if (!password) {
      setLocalError('请输入密码');
      return;
    }
    if (password.length < 6) {
      setLocalError('密码长度不能少于 6 位');
      return;
    }

    if (mode === 'register') {
      if (password !== confirmPassword) {
        setLocalError('两次输入的密码不一致');
        return;
      }
    }

    if (mode === 'login') {
      if (!captchaCode.trim()) {
        setLocalError('请输入安全验证码');
        return;
      }
    }

    setLoading(true);
    try {
      if (mode === 'login') {
        await login(cleanUser, password, captchaId, captchaCode.trim());
      } else {
        await register(cleanUser, password);
      }
      // Reset form on success
      setUsername('');
      setPassword('');
      setConfirmPassword('');
      setCaptchaCode('');
    } catch (err) {
      setLocalError(getErrorMessage(err) || '操作失败');
      if (mode === 'login') {
        fetchCaptcha();
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      onClick={(e) => {
        if (e.target === e.currentTarget) closeAuthModal();
      }}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
    >
      <div className="relative w-full max-w-md bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] overflow-hidden flex flex-col scale-100 animate-in zoom-in-95 duration-200">
        {/* Header background glow */}
        <div className="absolute top-0 inset-x-0 h-32 bg-gradient-to-b from-indigo-600/20 via-indigo-600/5 to-transparent pointer-events-none" />

        {/* Close Button */}
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            closeAuthModal();
          }}
          className="absolute top-4 right-4 z-30 p-1.5 text-slate-400 hover:text-white rounded-xl hover:bg-slate-800/80 transition active:scale-95 cursor-pointer"
          title="关闭"
          aria-label="关闭窗口"
        >
          <X className="h-4 w-4" />
        </button>

        {/* Modal Top */}
        <div className="p-6 pt-8 text-center relative z-10">
          <div className="h-12 w-12 rounded-2xl bg-gradient-to-tr from-indigo-600 to-violet-500 mx-auto flex items-center justify-center shadow-lg shadow-indigo-600/30 mb-3">
            <Shield className="h-6 w-6 text-white" />
          </div>
          <h3 className="text-xl font-bold text-white tracking-wide">
            {mode === 'login' ? '影视控制台用户登录' : '创建新账户'}
          </h3>
          <p className="text-xs text-slate-400 mt-1">
            {mode === 'login'
              ? '登录后可享受聚合下载调度、剧集合并与系统管理权限'
              : '注册后即可开启多源并发采集与高速下载功能'}
          </p>

          {/* Mode Tabs */}
          <div className="mt-5 grid grid-cols-2 p-1 bg-slate-950 border border-slate-800 rounded-2xl">
            <button
              type="button"
              onClick={() => {
                setMode('login');
                setLocalError('');
              }}
              className={`py-2 text-xs font-semibold rounded-xl transition ${
                mode === 'login'
                  ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
                  : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              密码登录
            </button>
            <button
              type="button"
              onClick={() => {
                setMode('register');
                setLocalError('');
              }}
              className={`py-2 text-xs font-semibold rounded-xl transition ${
                mode === 'register'
                  ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
                  : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              新用户注册
            </button>
          </div>
        </div>

        {/* Form Body */}
        <form onSubmit={handleSubmit} className="px-6 pb-6 space-y-4 relative z-10">
          {localError && (
            <div className="flex items-center space-x-2 p-3 rounded-xl bg-rose-500/10 border border-rose-500/30 text-rose-400 text-xs">
              <AlertCircle className="h-4 w-4 shrink-0" />
              <span>{localError}</span>
            </div>
          )}

          {/* Username Input */}
          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-slate-300">用户名</label>
            <div className="relative">
              <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-500">
                <UserIcon className="h-4 w-4" />
              </div>
              <input
                type="text"
                required
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                placeholder="请输入用户名..."
                className="w-full pl-10 pr-3.5 py-2.5 bg-slate-950 border border-slate-800 focus:border-indigo-500 rounded-xl text-sm text-slate-100 placeholder-slate-600 focus:outline-none transition"
              />
            </div>
          </div>

          {/* Password Input */}
          <div className="space-y-1.5">
            <label className="block text-xs font-medium text-slate-300">密码</label>
            <div className="relative">
              <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-500">
                <Lock className="h-4 w-4" />
              </div>
              <input
                type={showPassword ? 'text' : 'password'}
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="请输入登录密码（至少 6 位）..."
                className="w-full pl-10 pr-10 py-2.5 bg-slate-950 border border-slate-800 focus:border-indigo-500 rounded-xl text-sm text-slate-100 placeholder-slate-600 focus:outline-none transition"
              />
              <button
                type="button"
                onClick={() => setShowPassword((prev) => !prev)}
                className="absolute inset-y-0 right-0 pr-3.5 flex items-center text-slate-500 hover:text-slate-300 transition cursor-pointer"
                title={showPassword ? '隐藏密码' : '显示密码'}
                tabIndex={-1}
              >
                {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </div>

          {/* Confirm Password (Register mode) */}
          {mode === 'register' && (
            <div className="space-y-1.5 animate-fadeIn">
              <label className="block text-xs font-medium text-slate-300">确认密码</label>
              <div className="relative">
                <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-500">
                  <KeyRound className="h-4 w-4" />
                </div>
                <input
                  type={showConfirmPassword ? 'text' : 'password'}
                  required
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  placeholder="请再次确认登录密码..."
                  className="w-full pl-10 pr-10 py-2.5 bg-slate-950 border border-slate-800 focus:border-indigo-500 rounded-xl text-sm text-slate-100 placeholder-slate-600 focus:outline-none transition"
                />
                <button
                  type="button"
                  onClick={() => setShowConfirmPassword((prev) => !prev)}
                  className="absolute inset-y-0 right-0 pr-3.5 flex items-center text-slate-500 hover:text-slate-300 transition cursor-pointer"
                  title={showConfirmPassword ? '隐藏密码' : '显示密码'}
                  tabIndex={-1}
                >
                  {showConfirmPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                </button>
              </div>
            </div>
          )}

          {/* Captcha Input (Login mode) */}
          {mode === 'login' && (
            <div className="space-y-1.5 animate-fadeIn">
              <div className="flex items-center justify-between">
                <label className="block text-xs font-medium text-slate-300">安全验证码</label>
                <button
                  type="button"
                  onClick={fetchCaptcha}
                  disabled={captchaLoading}
                  className="text-[11px] text-slate-400 hover:text-indigo-400 transition inline-flex items-center space-x-1 cursor-pointer"
                  title="看不清？点击换一张"
                >
                  <RefreshCw className={`h-3 w-3 ${captchaLoading ? 'animate-spin' : ''}`} />
                  <span>换一张</span>
                </button>
              </div>
              <div className="flex items-center space-x-2">
                <div className="relative flex-1">
                  <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-500">
                    <ShieldCheck className="h-4 w-4" />
                  </div>
                  <input
                    type="text"
                    required
                    maxLength={6}
                    autoComplete="off"
                    value={captchaCode}
                    onChange={(e) => setCaptchaCode(e.target.value.toUpperCase())}
                    placeholder="请输入验证码..."
                    className="w-full pl-10 pr-3 py-2.5 bg-slate-950 border border-slate-800 focus:border-indigo-500 rounded-xl text-sm font-mono tracking-widest text-slate-100 placeholder-slate-600 focus:outline-none uppercase transition"
                  />
                </div>
                <div
                  onClick={fetchCaptcha}
                  className="h-10.5 w-28 shrink-0 rounded-xl overflow-hidden cursor-pointer border border-slate-800 hover:border-indigo-500/60 transition bg-slate-950 flex items-center justify-center select-none"
                  title="看不清？点击刷新验证码"
                >
                  {captchaSvg ? (
                    <img src={captchaSvg} alt="验证码" className="w-full h-full object-contain" />
                  ) : (
                    <Loader2 className="h-4 w-4 text-slate-500 animate-spin" />
                  )}
                </div>
              </div>
            </div>
          )}

          {/* Submit Button */}
          <button
            type="submit"
            disabled={loading}
            className={`w-full py-2.5 rounded-xl text-sm font-semibold text-white transition active:scale-95 flex items-center justify-center space-x-2 border border-indigo-500/30 cursor-pointer ${
              loading
                ? 'bg-indigo-600/50 cursor-not-allowed opacity-50'
                : 'bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40'
            }`}
          >
            {loading ? (
              <>
                <Loader2 className="h-4 w-4 animate-spin" />
                <span>正在处理中...</span>
              </>
            ) : mode === 'login' ? (
              <>
                <Shield className="h-4 w-4" />
                <span>立即安全登录</span>
              </>
            ) : (
              <>
                <Sparkles className="h-4 w-4" />
                <span>立即注册并登录</span>
              </>
            )}
          </button>
        </form>
      </div>
    </div>
  );
};
