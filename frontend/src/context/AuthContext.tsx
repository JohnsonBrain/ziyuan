import { getErrorMessage } from '../utils/error';
import React, { createContext, useContext, useState, useEffect, useRef } from 'react';
import { User, AuthResponse } from '../types';
import { api } from '../services/api';
import { useToast } from '../components/Toast';

interface AuthContextType {
  user: User | null;
  token: string | null;
  loading: boolean;
  isAdmin: boolean;
  login: (username: string, password: string, captchaId?: string, captchaCode?: string) => Promise<void>;
  register: (username: string, password: string) => Promise<void>;
  logout: () => void;
  refreshUser: () => Promise<void>;
  showAuthModal: boolean;
  authModalMode: 'login' | 'register';
  openLoginModal: (onSuccess?: (() => void) | React.MouseEvent) => void;
  openRegisterModal: (onSuccess?: (() => void) | React.MouseEvent) => void;
  closeAuthModal: () => void;
}

const AuthContext = createContext<AuthContextType | undefined>(undefined);

export const AuthProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const { success, error, info } = useToast();
  const [token, setToken] = useState<string | null>(() => localStorage.getItem('zy_auth_token'));
  const [user, setUser] = useState<User | null>(() => {
    try {
      const saved = localStorage.getItem('zy_auth_user');
      return saved ? JSON.parse(saved) : null;
    } catch {
      return null;
    }
  });
  const [loading, setLoading] = useState(true);

  // Modal control
  const [showAuthModal, setShowAuthModal] = useState(false);
  const [authModalMode, setAuthModalMode] = useState<'login' | 'register'>('login');
  const pendingCallbackRef = useRef<(() => void | Promise<void>) | null>(null);

  const openLoginModal = (onSuccess?: (() => void) | React.MouseEvent) => {
    pendingCallbackRef.current = typeof onSuccess === 'function' ? onSuccess : null;
    setAuthModalMode('login');
    setShowAuthModal(true);
  };

  const openRegisterModal = (onSuccess?: (() => void) | React.MouseEvent) => {
    pendingCallbackRef.current = typeof onSuccess === 'function' ? onSuccess : null;
    setAuthModalMode('register');
    setShowAuthModal(true);
  };

  const closeAuthModal = () => {
    pendingCallbackRef.current = null;
    setShowAuthModal(false);
  };

  // Fetch / refresh user profile on mount
  const refreshUser = async () => {
    const curToken = localStorage.getItem('zy_auth_token');
    if (!curToken) {
      setUser(null);
      setLoading(false);
      return;
    }

    try {
      const u = await api.getCurrentUser();
      setUser(u);
      localStorage.setItem('zy_auth_user', JSON.stringify(u));
    } catch (err) {
      // Only an explicit authentication/authorization rejection (401/403) should
      // destroy the local session. A network failure or a 5xx response (e.g. the
      // backend is still starting up or restarting) must NOT log the user out;
      // keep the cached profile and let the next request re-validate the token.
      const status = typeof (err as { status?: unknown }).status === 'number' ? (err as { status: number }).status : 0;
      if (status === 401 || status === 403) {
        console.warn('Auth token expired, invalid or account disabled:', err);
        localStorage.removeItem('zy_auth_token');
        localStorage.removeItem('zy_auth_user');
        setToken(null);
        setUser(null);
      } else {
        console.warn('Unable to verify session right now, keeping cached session:', err);
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    refreshUser();

    const handleUnauthorized = (e: Event) => {
      const custom = e as CustomEvent<{ message?: string }>;
      localStorage.removeItem('zy_auth_token');
      localStorage.removeItem('zy_auth_user');
      setToken(null);
      setUser(null);
      setAuthModalMode('login');
      setShowAuthModal(true);
      window.dispatchEvent(new CustomEvent('zy_auth_changed'));
      error(custom.detail?.message || '登录会话已过期，请重新登录');
    };

    window.addEventListener('zy_auth_unauthorized', handleUnauthorized);
    return () => {
      window.removeEventListener('zy_auth_unauthorized', handleUnauthorized);
    };
  }, [error]);

  // Run any pending post-login action only after the new user has been committed and
  // children (e.g. SearchPage) have rendered with the updated auth context. This makes
  // "login to continue download" actually submit the task instead of reopening the modal.
  useEffect(() => {
    if (!user) return;
    const cb = pendingCallbackRef.current;
    if (!cb) return;
    pendingCallbackRef.current = null;
    try {
      void Promise.resolve(cb()).catch((err) => {
        console.warn('Pending post-login action failed:', err);
      });
    } catch (err) {
      console.warn('Pending post-login action failed:', err);
    }
  }, [user]);

  const login = async (username: string, password: string, captchaId?: string, captchaCode?: string) => {
    try {
      const res: AuthResponse = await api.login(username, password, captchaId, captchaCode);
      localStorage.setItem('zy_auth_token', res.token);
      localStorage.setItem('zy_auth_user', JSON.stringify(res.user));
      setToken(res.token);
      setUser(res.user);
      setShowAuthModal(false);
      window.dispatchEvent(new CustomEvent('zy_auth_changed'));
      success(`欢迎回来，${res.user.username}！`);
    } catch (err) {
      error(`登录失败: ${getErrorMessage(err) || err}`);
      throw err;
    }
  };

  const register = async (username: string, password: string) => {
    try {
      const res: AuthResponse = await api.register(username, password);
      localStorage.setItem('zy_auth_token', res.token);
      localStorage.setItem('zy_auth_user', JSON.stringify(res.user));
      setToken(res.token);
      setUser(res.user);
      setShowAuthModal(false);
      window.dispatchEvent(new CustomEvent('zy_auth_changed'));
      success(`注册成功！已为您自动登录为 ${res.user.role === 'admin' ? '系统管理员' : '普通用户'}`);
    } catch (err) {
      error(`注册失败: ${getErrorMessage(err) || err}`);
      throw err;
    }
  };

  const logout = () => {
    localStorage.removeItem('zy_auth_token');
    localStorage.removeItem('zy_auth_user');
    setToken(null);
    setUser(null);
    window.dispatchEvent(new CustomEvent('zy_auth_changed'));
    info('已安全退出登录');
  };

  const isAdmin = user?.role === 'admin';

  return (
    <AuthContext.Provider
      value={{
        user,
        token,
        loading,
        isAdmin,
        login,
        register,
        logout,
        refreshUser,
        showAuthModal,
        authModalMode,
        openLoginModal,
        openRegisterModal,
        closeAuthModal,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
};

export const useAuth = (): AuthContextType => {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error('useAuth must be used within an AuthProvider');
  }
  return context;
};
