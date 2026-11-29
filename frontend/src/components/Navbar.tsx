import React, { useState, useRef, useEffect } from 'react';
import { Search, Download, Film, ShieldCheck, User, LogOut, KeyRound, ChevronDown } from 'lucide-react';
import { useAuth } from '../context/AuthContext';
import { ChangePasswordModal } from './ChangePasswordModal';

export type NavTab = 'search' | 'downloads' | 'admin';

interface NavbarProps {
  activeTab: NavTab;
  setActiveTab: (tab: NavTab) => void;
  activeDownloadCount: number;
}

export const Navbar: React.FC<NavbarProps> = ({
  activeTab,
  setActiveTab,
  activeDownloadCount,
}) => {
  const { user, isAdmin, logout, openLoginModal } = useAuth();
  const [showDropdown, setShowDropdown] = useState(false);
  const [showChangePwd, setShowChangePwd] = useState(false);
  const dropdownRef = useRef<HTMLDivElement>(null);

  // Close dropdown when clicking outside
  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as Node)) {
        setShowDropdown(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, []);

  return (
    <>
      <header className="sticky top-0 z-40 w-full border-b border-slate-800 bg-slate-900/90 backdrop-blur-md">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 h-16 flex items-center justify-between">
          {/* Left: Logo */}
          <div className="flex items-center space-x-3 cursor-pointer" onClick={() => setActiveTab('search')}>
            <div className="h-10 w-10 rounded-xl bg-gradient-to-tr from-indigo-600 to-violet-500 flex items-center justify-center shadow-lg shadow-indigo-500/20">
              <Film className="h-5 w-5 text-white" />
            </div>
            <div>
              <span className="font-bold text-lg text-white tracking-wide">ZIYUAN</span>
              <span className="ml-2 text-xs px-2 py-0.5 rounded bg-indigo-500/20 text-indigo-400 font-medium border border-indigo-500/30">
                CMS 聚合采集
              </span>
            </div>
          </div>

          {/* Center: Navigation Tabs */}
          <nav className="hidden md:flex items-center space-x-1 sm:space-x-2">
            <button
              onClick={() => setActiveTab('search')}
              className={`flex items-center space-x-2 px-3.5 py-2 rounded-lg text-sm font-medium transition-all ${
                activeTab === 'search'
                  ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
                  : 'text-slate-400 hover:text-slate-200 hover:bg-slate-800/60'
              }`}
            >
              <Search className="h-4 w-4" />
              <span>影视搜索</span>
            </button>

            <button
              onClick={() => setActiveTab('downloads')}
              className={`relative flex items-center space-x-2 px-3.5 py-2 rounded-lg text-sm font-medium transition-all ${
                activeTab === 'downloads'
                  ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
                  : 'text-slate-400 hover:text-slate-200 hover:bg-slate-800/60'
              }`}
            >
              <Download className="h-4 w-4" />
              <span>下载管理</span>
              {activeDownloadCount > 0 && (
                <span className="ml-1.5 px-1.5 py-0.5 text-xs font-bold rounded-full bg-emerald-500 text-white animate-pulse">
                  {activeDownloadCount}
                </span>
              )}
            </button>

            {/* Admin Management Tab (Only visible to admin) */}
            {isAdmin && (
              <button
                onClick={() => setActiveTab('admin')}
                className={`flex items-center space-x-2 px-3.5 py-2 rounded-lg text-sm font-medium transition-all ${
                  activeTab === 'admin'
                    ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
                    : 'text-indigo-400 hover:text-indigo-200 hover:bg-indigo-950/40 border border-indigo-500/20'
                }`}
              >
                <ShieldCheck className="h-4 w-4" />
                <span>管理页</span>
              </button>
            )}
          </nav>

          {/* Right: User Auth & Profile Dropdown */}
          <div className="flex items-center space-x-3">
            {user ? (
              <div className="relative" ref={dropdownRef}>
                <button
                  onClick={() => setShowDropdown(!showDropdown)}
                  className="flex items-center space-x-2 p-1.5 pl-2.5 pr-2 rounded-xl bg-slate-800/70 border border-slate-700/80 hover:bg-slate-800 text-slate-200 transition text-xs font-medium"
                >
                  <div className="h-6 w-6 rounded-lg bg-gradient-to-tr from-indigo-500 to-violet-600 flex items-center justify-center text-white font-bold uppercase text-[11px]">
                    {user.username[0]}
                  </div>
                  <span className="max-w-[100px] truncate">{user.username}</span>
                  {user.role === 'admin' ? (
                    <span className="px-1.5 py-0.2 rounded bg-indigo-500/20 text-indigo-400 text-[10px] font-semibold border border-indigo-500/30">
                      管理员
                    </span>
                  ) : (
                    <span className="px-1.5 py-0.2 rounded bg-slate-700 text-slate-300 text-[10px]">
                      用户
                    </span>
                  )}
                  <ChevronDown className="h-3.5 w-3.5 text-slate-400" />
                </button>

                {/* Dropdown Menu */}
                {showDropdown && (
                  <div className="absolute right-0 mt-2 w-52 bg-slate-900 border border-slate-800 rounded-2xl shadow-2xl p-1.5 z-50 animate-fadeIn">
                    <div className="px-3 py-2 border-b border-slate-800 text-xs">
                      <div className="text-slate-400 text-[11px]">已登录账号</div>
                      <div className="font-bold text-white truncate">{user.username}</div>
                      <div className="text-[11px] text-indigo-400 mt-0.5">
                        {user.role === 'admin' ? '系统管理员权限' : '普通注册用户'}
                      </div>
                    </div>

                    <div className="py-1">
                      {isAdmin && (
                        <button
                          onClick={() => {
                            setActiveTab('admin');
                            setShowDropdown(false);
                          }}
                          className="w-full flex items-center space-x-2 px-3 py-2 rounded-xl text-xs text-slate-300 hover:text-white hover:bg-slate-800/80 transition"
                        >
                          <ShieldCheck className="h-3.5 w-3.5 text-indigo-400" />
                          <span>打开管理控制台</span>
                        </button>
                      )}

                      <button
                        onClick={() => {
                          setShowChangePwd(true);
                          setShowDropdown(false);
                        }}
                        className="w-full flex items-center space-x-2 px-3 py-2 rounded-xl text-xs text-slate-300 hover:text-white hover:bg-slate-800/80 transition"
                      >
                        <KeyRound className="h-3.5 w-3.5 text-slate-400" />
                        <span>修改登录密码</span>
                      </button>

                      <button
                        onClick={() => {
                          logout();
                          setShowDropdown(false);
                        }}
                        className="w-full flex items-center space-x-2 px-3 py-2 rounded-xl text-xs text-rose-400 hover:bg-rose-500/10 transition"
                      >
                        <LogOut className="h-3.5 w-3.5" />
                        <span>退出当前登录</span>
                      </button>
                    </div>
                  </div>
                )}
              </div>
            ) : (
              <div className="flex items-center space-x-2">
                <button
                  onClick={openLoginModal}
                  className="flex items-center space-x-1.5 px-3.5 py-2 rounded-xl bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-semibold transition shadow-md shadow-indigo-600/20"
                >
                  <User className="h-3.5 w-3.5" />
                  <span>登录 / 注册</span>
                </button>
              </div>
            )}
          </div>
        </div>

        {/* Mobile Navigation bar */}
        <div className="flex md:hidden items-center justify-around px-2 py-2 border-t border-slate-800/80 bg-slate-950 text-xs">
          <button
            onClick={() => setActiveTab('search')}
            className={`p-2 rounded-lg ${activeTab === 'search' ? 'text-indigo-400 font-bold' : 'text-slate-400'}`}
          >
            搜索
          </button>
          <button
            onClick={() => setActiveTab('downloads')}
            className={`p-2 rounded-lg ${activeTab === 'downloads' ? 'text-indigo-400 font-bold' : 'text-slate-400'}`}
          >
            下载 ({activeDownloadCount})
          </button>
          {isAdmin && (
            <button
              onClick={() => setActiveTab('admin')}
              className={`p-2 rounded-lg ${activeTab === 'admin' ? 'text-indigo-400 font-bold' : 'text-slate-400'}`}
            >
              管理页
            </button>
          )}
        </div>
      </header>

      {/* Change Password Modal */}
      <ChangePasswordModal isOpen={showChangePwd} onClose={() => setShowChangePwd(false)} />
    </>
  );
};
