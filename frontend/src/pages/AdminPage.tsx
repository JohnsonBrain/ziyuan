import { getErrorMessage } from '../utils/error';
import React, { useCallback, useEffect, useState } from 'react';
import {
  ShieldAlert,
  Users,
  Activity,
  HardDrive,
  Cpu,
  Clock,
  Server,
  Download,
  Plus,
  Trash2,
  KeyRound,
  UserCheck,
  UserX,
  ShieldCheck,
  Search,
  RefreshCw,
  Loader2,
  Sliders,
  CheckCircle2,
  AlertTriangle,
  ArrowRight,
  ChevronLeft,
  ChevronRight,
  X,
  Stethoscope,
  XCircle,
  Database,
  Zap,
} from 'lucide-react';
import { User, UserRole } from '../types';
import { api } from '../services/api';
import { useAuth } from '../context/AuthContext';
import { useToast } from '../components/Toast';
import { ConfirmModal } from '../components/ConfirmModal';
import { pageCount } from '../utils/pagination';

const SourcesPage = React.lazy(() => import('./SourcesPage').then((m) => ({ default: m.SourcesPage })));
const SettingsPage = React.lazy(() => import('./SettingsPage').then((m) => ({ default: m.SettingsPage })));

const AdminTabLoading: React.FC = () => (
  <div className="py-20 flex flex-col items-center justify-center space-y-3">
    <Loader2 className="h-6 w-6 text-indigo-500 animate-spin" />
    <span className="text-xs text-slate-400">模块加载中...</span>
  </div>
);

// Each panel owns its request. A slow diagnostic never blocks the other panels.
function useAdminRequest<T>(enabled: boolean, load: (signal: AbortSignal) => Promise<T>) {
  const [revision, setRevision] = useState(0);
  const [data, setData] = useState<T | null>(null);
  const [failure, setFailure] = useState('');
  const [loading, setLoading] = useState(enabled);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setFailure('');
    load(signal).then(result => {
      if (!signal.aborted) setData(result);
    }).catch(err => {
      if (signal.aborted) return;
      setData(null);
      setFailure(getErrorMessage(err) || '加载失败');
    }).finally(() => {
      if (!signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [enabled, load, revision]);
  return { data, failure, loading: enabled && loading, refresh: () => setRevision(r => r + 1) };
}

const userPageSize = 10;

export const AdminPage: React.FC = () => {
  const { user: currentUser, isAdmin } = useAuth();
  const { success, error, info } = useToast();

  const [activeTab, setActiveTab] = useState<'overview' | 'sources' | 'settings' | 'users'>('overview');
  const overview = useAdminRequest(isAdmin, api.getAdminStats);
  const stats = overview.data;
  const health = useAdminRequest(isAdmin && activeTab === 'overview', api.getSystemHealth);
  const { data: healthReport, loading: healthLoading } = health;

  const healthLabel = healthLoading ? '体检中' : !healthReport ? '未知'
    : { healthy: '健康', warning: '需关注', critical: '异常' }[healthReport.overallStatus];
  const healthColor = healthLoading || !healthReport ? 'text-slate-400'
    : { healthy: 'text-emerald-400', warning: 'text-amber-400', critical: 'text-rose-400' }[healthReport.overallStatus];

  const [userSearchText, setUserSearchText] = useState('');
  const [query, setQuery] = useState('');
  const [roleFilter, setRoleFilter] = useState<'all' | UserRole>('all');
  const [userPage, setUserPage] = useState(1);
  const typing = userSearchText.trim() !== query;
  useEffect(() => {
    if (!typing) return;
    const timer = window.setTimeout(() => {
      setQuery(userSearchText.trim());
      setUserPage(1);
    }, 250);
    return () => window.clearTimeout(timer);
  }, [userSearchText, typing]);

  const loadUsers = useCallback((signal: AbortSignal) =>
    api.getAdminUsers(userPage, userPageSize, roleFilter, query, signal), [userPage, roleFilter, query]);
  const list = useAdminRequest(isAdmin && activeTab === 'users' && !typing, loadUsers);
  const usersLoading = typing || list.loading;
  const userCounts = list.data?.counts;
  const totalUsers = list.data?.total ?? 0;
  const totalUserPages = pageCount(totalUsers, userPageSize);
  const currentSafeUserPage = list.data?.page ?? 1;
  const pagedUsers = list.data?.users ?? [];
  const refreshing = overview.loading || list.loading || healthLoading;

  const refreshUsers = () => {
    list.refresh();
    overview.refresh();
  };

  const handleRefresh = () => {
    overview.refresh();
    if (activeTab === 'users') list.refresh();
    if (activeTab === 'overview') health.refresh();
  };

  // Modals state
  const [showAddUserModal, setShowAddUserModal] = useState(false);
  const [newUsername, setNewUsername] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [newRole, setNewRole] = useState<UserRole>('user');
  const [addLoading, setAddLoading] = useState(false);

  // Reset Password Modal
  const [resetTargetUser, setResetTargetUser] = useState<User | null>(null);
  const [resetPasswordVal, setResetPasswordVal] = useState('');
  const [resetLoading, setResetLoading] = useState(false);

  // Delete User Confirm Modal
  const [deleteTargetUser, setDeleteTargetUser] = useState<User | null>(null);
  const [deleteLoading, setDeleteLoading] = useState(false);

  useEffect(() => {
    if (!showAddUserModal) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        setShowAddUserModal(false);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [showAddUserModal]);

  useEffect(() => {
    if (!resetTargetUser) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        setResetTargetUser(null);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [resetTargetUser]);

  // Toggle user active status
  const handleToggleUserStatus = async (targetUser: User) => {
    const nextStatus = targetUser.status === 1 ? 0 : 1;
    try {
      await api.updateAdminUserStatus(targetUser.id, nextStatus);
      refreshUsers();
      if (nextStatus === 1) {
        success(`已解禁用户「${targetUser.username}」`);
      } else {
        info(`已禁用用户「${targetUser.username}」`);
      }
    } catch (err) {
      error(getErrorMessage(err) || '切换状态失败');
    }
  };

  // Toggle user role
  const handleToggleUserRole = async (targetUser: User) => {
    const nextRole: UserRole = targetUser.role === 'admin' ? 'user' : 'admin';
    try {
      await api.updateAdminUserRole(targetUser.id, nextRole);
      refreshUsers();
      success(`已将用户「${targetUser.username}」角色更改为 ${nextRole === 'admin' ? '系统管理员' : '普通用户'}`);
    } catch (err) {
      error(getErrorMessage(err) || '更改权限失败');
    }
  };

  // Delete user
  const handleDeleteUser = (targetUser: User) => {
    setDeleteTargetUser(targetUser);
  };

  const confirmDeleteUser = async () => {
    if (!deleteTargetUser) return;
    setDeleteLoading(true);
    try {
      await api.deleteAdminUser(deleteTargetUser.id);
      refreshUsers();
      success(`已删除用户「${deleteTargetUser.username}」`);
      setDeleteTargetUser(null);
    } catch (err) {
      error(getErrorMessage(err) || '删除用户失败');
    } finally {
      setDeleteLoading(false);
    }
  };

  // Add new user
  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newUsername.trim() || !newPassword) return;

    setAddLoading(true);
    try {
      const created = await api.createAdminUser(newUsername.trim(), newPassword, newRole);
      refreshUsers();
      success(`成功创建用户「${created.username}」！`);
      setShowAddUserModal(false);
      setNewUsername('');
      setNewPassword('');
      setNewRole('user');
    } catch (err) {
      error(getErrorMessage(err) || '创建用户失败');
    } finally {
      setAddLoading(false);
    }
  };

  // Reset Password
  const handleResetPassword = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!resetTargetUser || !resetPasswordVal) return;

    setResetLoading(true);
    try {
      await api.resetAdminUserPassword(resetTargetUser.id, resetPasswordVal);
      success(`已成功重置用户「${resetTargetUser.username}」的密码`);
      setResetTargetUser(null);
      setResetPasswordVal('');
    } catch (err) {
      error(getErrorMessage(err) || '重置密码失败');
    } finally {
      setResetLoading(false);
    }
  };

  // Format bytes helper
  const formatBytes = (bytes: number) => {
    if (!bytes || bytes <= 0) return '0 MB';
    if (bytes >= 1024 * 1024 * 1024) {
      return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
    }
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  };

  // Format uptime helper
  const formatUptime = (seconds: number) => {
    if (!seconds || seconds <= 0) return '0 秒';
    const d = Math.floor(seconds / 86400);
    const h = Math.floor((seconds % 86400) / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    if (d > 0) return `${d}天 ${h}小时`;
    if (h > 0) return `${h}小时 ${m}分`;
    return `${m}分钟`;
  };

  if (!isAdmin) {
    return (
      <div className="py-24 text-center space-y-4 max-w-md mx-auto">
        <div className="h-16 w-16 rounded-3xl bg-rose-500/10 border border-rose-500/20 text-rose-400 mx-auto flex items-center justify-center">
          <ShieldAlert className="h-8 w-8" />
        </div>
        <h2 className="text-xl font-bold text-white">权限不足</h2>
        <p className="text-sm text-slate-400">
          管理后台仅供拥有「系统管理员」角色的账号访问。请使用管理员账号登录。
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {/* Header Banner */}
      <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between pb-4 border-b border-slate-800 gap-4">
        <div>
          <div className="flex items-center space-x-2">
            <h2 className="text-xl font-bold text-white flex items-center space-x-2">
              <ShieldCheck className="h-6 w-6 text-indigo-400" />
              <span>系统综合管理控制台</span>
            </h2>
            <span className="px-2 py-0.5 rounded-full text-[11px] font-semibold bg-indigo-500/10 text-indigo-400 border border-indigo-500/30">
              Admin Console
            </span>
          </div>
          <p className="text-xs text-slate-400 mt-1">
            系统运营看板 · 用户权限生命周期管理 · 全局注册与下载调度策略控制
          </p>
        </div>

        <div className="flex items-center space-x-2.5">
          <button
            onClick={handleRefresh}
            disabled={refreshing}
            className="flex items-center space-x-1.5 px-3.5 py-2 rounded-xl bg-slate-900 border border-slate-800 hover:bg-slate-800 text-slate-300 text-xs font-medium transition"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            <span>刷新数据</span>
          </button>
        </div>
      </div>

      {/* Tabs */}
      <div className="flex items-center space-x-2 border-b border-slate-800/80 pb-2 text-xs">
        <button
          onClick={() => { if (activeTab !== 'overview') overview.refresh(); setActiveTab('overview'); }}
          className={`flex items-center space-x-1.5 px-4 py-2 rounded-xl font-medium transition ${
            activeTab === 'overview'
              ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
              : 'text-slate-400 hover:text-slate-200 hover:bg-slate-900'
          }`}
        >
          <Activity className="h-4 w-4" />
          <span>运营监控总览</span>
        </button>

        <button
          onClick={() => setActiveTab('sources')}
          className={`flex items-center space-x-1.5 px-4 py-2 rounded-xl font-medium transition ${
            activeTab === 'sources'
              ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
              : 'text-slate-400 hover:text-slate-200 hover:bg-slate-900'
          }`}
        >
          <Server className="h-4 w-4" />
          <span>采集源站点</span>
          {stats && (
            <span className="px-1.5 py-0.2 rounded-full bg-slate-950 text-[10px] text-emerald-400 border border-slate-800">
              {stats.enabledSources}/{stats.totalSources}
            </span>
          )}
        </button>

        <button
          onClick={() => setActiveTab('settings')}
          className={`flex items-center space-x-1.5 px-4 py-2 rounded-xl font-medium transition ${
            activeTab === 'settings'
              ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
              : 'text-slate-400 hover:text-slate-200 hover:bg-slate-900'
          }`}
        >
          <Sliders className="h-4 w-4" />
          <span>系统配置</span>
        </button>

        <button
          onClick={() => setActiveTab('users')}
          className={`flex items-center space-x-1.5 px-4 py-2 rounded-xl font-medium transition ${
            activeTab === 'users'
              ? 'bg-indigo-600 text-white shadow-md shadow-indigo-600/30'
              : 'text-slate-400 hover:text-slate-200 hover:bg-slate-900'
          }`}
        >
          <Users className="h-4 w-4" />
          <span>用户权限管理</span>
          <span className="px-1.5 py-0.2 rounded-full bg-slate-950 text-[10px] text-slate-300 border border-slate-800">
            {stats?.totalUsers ?? '—'}
          </span>
        </button>
      </div>

      {/* Tab 1: Overview */}
      {activeTab === 'overview' && (
        <div className="space-y-6">
          {overview.failure && (
            <div role="alert" className="text-sm text-amber-300">
              统计数据加载失败，{overview.failure} <button onClick={overview.refresh} className="underline">重试</button>
            </div>
          )}
          {/* Top Metric Cards */}
          <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-4">
            <div className="p-4 rounded-2xl bg-slate-900/60 border border-slate-800 space-y-1">
              <div className="flex items-center justify-between text-slate-400 text-xs">
                <span>注册用户数</span>
                <Users className="h-4 w-4 text-indigo-400" />
              </div>
              <div className="text-2xl font-bold text-white">{stats?.totalUsers ?? '-'}</div>
              <div className="text-[11px] text-emerald-400">已启用 {stats?.activeUsers ?? '—'} 人</div>
            </div>

            <div className="p-4 rounded-2xl bg-slate-900/60 border border-slate-800 space-y-1">
              <div className="flex items-center justify-between text-slate-400 text-xs">
                <span>上次测速在线</span>
                <Server className="h-4 w-4 text-emerald-400" />
              </div>
              <div className="text-2xl font-bold text-white">{stats?.checkedSources ? stats.onlineSources : '—'}</div>
              <div className="text-[11px] text-slate-400">已测 {stats?.checkedSources ?? '—'} / 已启用 {stats?.enabledSources ?? '—'} 个</div>
            </div>

            <div className="p-4 rounded-2xl bg-slate-900/60 border border-slate-800 space-y-1">
              <div className="flex items-center justify-between text-slate-400 text-xs">
                <span>当前活跃下载</span>
                <Download className="h-4 w-4 text-amber-400" />
              </div>
              <div className="text-2xl font-bold text-white">{stats?.activeTasks ?? '-'}</div>
              <div className="text-[11px] text-indigo-400">已完成 {stats?.completedTasks ?? '—'} 部</div>
            </div>

            <div className="p-4 rounded-2xl bg-slate-900/60 border border-slate-800 space-y-1">
              <div className="flex items-center justify-between text-slate-400 text-xs">
                <span>已下载视频占用</span>
                <HardDrive className="h-4 w-4 text-purple-400" />
              </div>
              <div className="text-2xl font-bold text-white">
                {stats ? formatBytes(stats.totalStorageBytes) : '—'}
              </div>
              <div className="text-[11px] text-slate-400">已归档剧集文件</div>
            </div>

            <div className="p-4 rounded-2xl bg-slate-900/60 border border-slate-800 space-y-1">
              <div className="flex items-center justify-between text-slate-400 text-xs">
                <span>系统内存分配</span>
                <Cpu className="h-4 w-4 text-cyan-400" />
              </div>
              <div className="text-2xl font-bold text-white">
                {stats ? stats.memoryAllocMb.toFixed(1) + ' MB' : '—'}
              </div>
              <div className="text-[11px] text-slate-400">协程数 {stats?.goroutines ?? '—'}</div>
            </div>

            <div className="p-4 rounded-2xl bg-slate-900/60 border border-slate-800 space-y-1">
              <div className="flex items-center justify-between text-slate-400 text-xs">
                <span>服务持续运行时长</span>
                <Clock className="h-4 w-4 text-rose-400" />
              </div>
              <div className="text-lg font-bold text-white truncate">
                {stats ? formatUptime(stats.uptimeSeconds) : '—'}
              </div>
              <div className={'text-[11px] ' + healthColor}>服务状态 · {healthLabel}</div>
            </div>
          </div>

          {/* System Health Diagnostic Dashboard */}
          <div className="p-5 rounded-2xl bg-slate-900/70 border border-slate-800 shadow-xl space-y-4">
            <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between gap-3 pb-3 border-b border-slate-800/80">
              <div className="flex items-center space-x-2.5">
                <div className="p-2 rounded-xl bg-indigo-500/10 text-indigo-400 border border-indigo-500/20">
                  <Stethoscope className="h-5 w-5" />
                </div>
                <div>
                  <div className="flex items-center space-x-2">
                    <h3 className="text-sm font-bold text-white tracking-wide">
                      系统健康体检
                    </h3>
                    {healthReport && (
                      <span
                        className={`px-2 py-0.5 rounded-full text-[11px] font-bold border ${
                          healthReport.overallStatus === 'healthy'
                            ? 'bg-emerald-500/10 text-emerald-400 border-emerald-500/30'
                            : healthReport.overallStatus === 'warning'
                            ? 'bg-amber-500/10 text-amber-400 border-amber-500/30'
                            : 'bg-rose-500/10 text-rose-400 border-rose-500/30'
                        }`}
                      >
                        {healthReport.overallStatus === 'healthy'
                          ? '体检通过'
                          : healthReport.overallStatus === 'warning'
                          ? '有检查项需要关注'
                          : '体检告警'}
                      </span>
                    )}
                  </div>
                  <p className="text-[11px] text-slate-400 mt-0.5">
                    检查数据库、磁盘写入、FFmpeg 和 Go 运行状态，汇总采集源最近一次测速结果
                  </p>
                </div>
              </div>

              <div className="flex items-center space-x-2 shrink-0">
                {healthReport?.diagnosedAt && (
                  <span className="text-[11px] text-slate-500 hidden md:inline">
                    上次体检: {new Date(healthReport.diagnosedAt).toLocaleTimeString()}
                  </span>
                )}
                <button
                  type="button"
                  onClick={health.refresh}
                  disabled={healthLoading}
                  className="inline-flex items-center space-x-1.5 px-3 py-1.5 rounded-xl bg-indigo-600/20 hover:bg-indigo-600/30 text-indigo-300 hover:text-white border border-indigo-500/30 text-xs font-semibold transition cursor-pointer disabled:opacity-50"
                  title="重新检查系统状态"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${healthLoading ? 'animate-spin' : ''}`} />
                  <span>{healthLoading ? '正在体检诊断...' : '重新体检'}</span>
                </button>
              </div>
            </div>

            {health.failure ? (
              <div role="alert" className="py-6 text-center text-sm text-amber-300">
                体检报告加载失败，{health.failure}。请点击“重新体检”重试。
              </div>
            ) : healthReport ? (
              <div className="space-y-4">
                {/* Score & Summary Banner */}
                <div
                  className={`p-4 rounded-xl border flex flex-col md:flex-row items-start md:items-center justify-between gap-4 ${
                    healthReport.overallStatus === 'healthy'
                      ? 'bg-emerald-950/20 border-emerald-500/25'
                      : healthReport.overallStatus === 'warning'
                      ? 'bg-amber-950/20 border-amber-500/25'
                      : 'bg-rose-950/20 border-rose-500/25'
                  }`}
                >
                  <div className="flex items-center space-x-4">
                    <div
                      className={`h-14 w-14 rounded-2xl flex flex-col items-center justify-center font-black text-2xl border shadow-inner ${
                        healthReport.overallStatus === 'healthy'
                          ? 'bg-emerald-500/10 text-emerald-400 border-emerald-500/30'
                          : healthReport.overallStatus === 'warning'
                          ? 'bg-amber-500/10 text-amber-400 border-amber-500/30'
                          : 'bg-rose-500/10 text-rose-400 border-rose-500/30'
                      }`}
                    >
                      <span>{healthReport.overallScore}</span>
                      <span className="text-[9px] -mt-1 font-normal opacity-70">/ 100</span>
                    </div>
                    <div className="space-y-0.5">
                      <div className="text-xs font-semibold text-slate-200">
                        {healthReport.summary}
                      </div>
                      <div className="text-[11px] text-slate-400">
                        已通过 {healthReport.items.filter((i) => i.status === 'pass').length} 项指标检查
                        {healthReport.items.filter((i) => i.status !== 'pass').length > 0 &&
                          `，有 ${healthReport.items.filter((i) => i.status !== 'pass').length} 项建议排查优化`}
                      </div>
                    </div>
                  </div>

                  <div className="text-right shrink-0 hidden sm:block">
                    <div className="text-[11px] text-slate-500">本次检查</div>
                    <div className="text-xs font-mono font-bold text-slate-300">
                      {healthReport.items.length} 项
                    </div>
                  </div>
                </div>

                {/* Diagnostic Items Cards */}
                <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3">
                  {healthReport.items.map((item, idx) => {
                    const isPass = item.status === 'pass';
                    const isWarn = item.status === 'warn';
                    const isFail = item.status === 'fail';

                    return (
                      <div
                        key={idx}
                        className={`p-3.5 rounded-xl border flex flex-col justify-between space-y-2.5 transition ${
                          isPass
                            ? 'bg-slate-950/80 border-slate-800 hover:border-slate-700'
                            : isWarn
                            ? 'bg-amber-950/15 border-amber-500/30 hover:border-amber-500/50'
                            : 'bg-rose-950/15 border-rose-500/30 hover:border-rose-500/50'
                        }`}
                      >
                        <div className="space-y-1.5">
                          <div className="flex items-center justify-between">
                            <span className="text-xs font-bold text-slate-200 flex items-center space-x-1.5">
                              {item.category === 'database' && <Database className="h-3.5 w-3.5 text-indigo-400" />}
                              {item.category === 'storage' && <HardDrive className="h-3.5 w-3.5 text-purple-400" />}
                              {item.category === 'engine' && <Zap className="h-3.5 w-3.5 text-amber-400" />}
                              {item.category === 'sources' && <Server className="h-3.5 w-3.5 text-emerald-400" />}
                              {item.category === 'runtime' && <Cpu className="h-3.5 w-3.5 text-cyan-400" />}
                              <span>{item.name}</span>
                            </span>

                            <span
                              className={`inline-flex items-center space-x-1 px-2 py-0.5 rounded-full text-[10px] font-semibold border ${
                                isPass
                                  ? 'bg-emerald-500/10 text-emerald-400 border-emerald-500/25'
                                  : isWarn
                                  ? 'bg-amber-500/10 text-amber-400 border-amber-500/25'
                                  : 'bg-rose-500/10 text-rose-400 border-rose-500/25'
                              }`}
                            >
                              {isPass && <CheckCircle2 className="h-2.5 w-2.5" />}
                              {isWarn && <AlertTriangle className="h-2.5 w-2.5" />}
                              {isFail && <XCircle className="h-2.5 w-2.5" />}
                              <span>{isPass ? '正常' : isWarn ? '提示' : '异常'}</span>
                            </span>
                          </div>

                          <div className="text-xs font-medium text-slate-300">
                            {item.summary}
                          </div>

                          <div className="text-[11px] text-slate-500 line-clamp-2" title={item.details}>
                            {item.details}
                          </div>
                        </div>

                        {item.suggestion && (
                          <div className="pt-2 border-t border-slate-800/80 flex items-center justify-between text-[11px] text-amber-300/90 bg-amber-500/5 -mx-3.5 -mb-3.5 p-2.5 rounded-b-xl">
                            <span className="line-clamp-1 flex-1 mr-2" title={item.suggestion}>
                              💡 {item.suggestion}
                            </span>
                            {item.category === 'sources' && (
                              <button
                                type="button"
                                onClick={() => setActiveTab('sources')}
                                className="text-amber-400 hover:text-white underline text-[10px] shrink-0 font-bold"
                              >
                                调优
                              </button>
                            )}
                            {(item.category === 'engine' || item.category === 'storage') && (
                              <button
                                type="button"
                                onClick={() => setActiveTab('settings')}
                                className="text-amber-400 hover:text-white underline text-[10px] shrink-0 font-bold"
                              >
                                前往配置
                              </button>
                            )}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            ) : (
              <div className="py-6 text-center text-xs text-slate-500 space-y-2">
                <Loader2 className="h-5 w-5 animate-spin mx-auto text-indigo-400" />
                <p>正在加载体检报告…</p>
              </div>
            )}
          </div>

          {/* Quick Access Cards */}
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <div
              onClick={() => setActiveTab('sources')}
              className="bg-slate-900 hover:bg-slate-800/80 border border-slate-800 rounded-2xl p-4 cursor-pointer transition group"
            >
              <div className="flex items-center justify-between">
                <div className="flex items-center space-x-2">
                  <Server className="h-5 w-5 text-indigo-400 group-hover:scale-110 transition-transform" />
                  <span className="font-semibold text-white text-xs">采集源站点管理</span>
                </div>
                <span className="text-[11px] text-indigo-400 font-medium flex items-center space-x-1">
                  <span>去管理</span>
                  <ArrowRight className="h-3 w-3" />
                </span>
              </div>
              <p className="text-[11px] text-slate-400 mt-2">
                启用/停用采集源，批量操作，测速与自定义源扩展
              </p>
            </div>

            <div
              onClick={() => setActiveTab('settings')}
              className="bg-slate-900 hover:bg-slate-800/80 border border-slate-800 rounded-2xl p-4 cursor-pointer transition group"
            >
              <div className="flex items-center justify-between">
                <div className="flex items-center space-x-2">
                  <Sliders className="h-5 w-5 text-indigo-400 group-hover:scale-110 transition-transform" />
                  <span className="font-semibold text-white text-xs">系统参数设置</span>
                </div>
                <span className="text-[11px] text-indigo-400 font-medium flex items-center space-x-1">
                  <span>去配置</span>
                  <ArrowRight className="h-3 w-3" />
                </span>
              </div>
              <p className="text-[11px] text-slate-400 mt-2">
                下载目录、并发协程、FFmpeg MP4转封装及注册开放策略
              </p>
            </div>

            <div
              onClick={() => setActiveTab('users')}
              className="bg-slate-900 hover:bg-slate-800/80 border border-slate-800 rounded-2xl p-4 cursor-pointer transition group"
            >
              <div className="flex items-center justify-between">
                <div className="flex items-center space-x-2">
                  <Users className="h-5 w-5 text-indigo-400 group-hover:scale-110 transition-transform" />
                  <span className="font-semibold text-white text-xs">用户与权限</span>
                </div>
                <span className="text-[11px] text-indigo-400 font-medium flex items-center space-x-1">
                  <span>去管理</span>
                  <ArrowRight className="h-3 w-3" />
                </span>
              </div>
              <p className="text-[11px] text-slate-400 mt-2">
                用户账号生命周期、角色授权、账号解禁与密码重置
              </p>
            </div>
          </div>
        </div>
      )}

      {/* Tab 2: Sources Management */}
      {activeTab === 'sources' && (
        <div className="pt-2">
          <React.Suspense fallback={<AdminTabLoading />}>
            <SourcesPage />
          </React.Suspense>
        </div>
      )}

      {/* Tab 3: System Settings */}
      {activeTab === 'settings' && (
        <div className="pt-2">
          <React.Suspense fallback={<AdminTabLoading />}>
            <SettingsPage />
          </React.Suspense>
        </div>
      )}

      {/* Tab 4: Users Management */}
      {activeTab === 'users' && (
        <div className="space-y-4">
          {/* Action Bar */}
          <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between gap-3 p-4 bg-slate-900/60 border border-slate-800 rounded-2xl">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative w-56">
                <Search className="absolute left-3 top-2.5 h-3.5 w-3.5 text-slate-400" />
                <input
                  type="text"
                  value={userSearchText}
                  onChange={(e) => setUserSearchText(e.target.value)}
                  placeholder="搜索用户名..."
                  className="w-full bg-slate-950 border border-slate-800 rounded-xl pl-8 pr-7 py-1.5 text-xs text-slate-100 placeholder-slate-500 focus:outline-none focus:border-indigo-500"
                />
                {userSearchText && (
                  <button
                    type="button"
                    onClick={() => setUserSearchText('')}
                    className="absolute right-2.5 top-2 p-0.5 text-slate-400 hover:text-white rounded transition"
                    title="清空搜索"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>

              <div className="flex items-center space-x-1 text-xs">
                {(['all', 'admin', 'user'] as const).map((r) => {
                  const label = r === 'all' ? '全部角色' : r === 'admin' ? '仅管理员' : '普通用户';
                  const count = userCounts?.[r] ?? '—';
                  const isActive = roleFilter === r;
                  return (
                    <button
                      key={r}
                      onClick={() => { setRoleFilter(r); setUserPage(1); }}
                      className={`flex items-center space-x-1.5 px-3 py-1.5 rounded-xl font-medium transition ${
                        isActive
                          ? 'bg-indigo-600 text-white'
                          : 'bg-slate-950 text-slate-400 hover:text-slate-200 border border-slate-800'
                      }`}
                    >
                      <span>{label}</span>
                      <span
                        className={`text-[10px] px-1.5 py-0.2 rounded-full font-mono ${
                          isActive
                            ? 'bg-white/20 text-white'
                            : 'bg-slate-800 text-slate-400'
                        }`}
                      >
                        {count}
                      </span>
                    </button>
                  );
                })}
              </div>

              {!usersLoading && !list.failure && (userSearchText.trim() || roleFilter !== 'all') && (
                <span className="text-[11px] text-slate-400 self-center hidden lg:inline">
                  共找到 <strong className="text-indigo-400 font-mono">{totalUsers}</strong> 位用户（总计 {userCounts?.all ?? '—'} 位）
                </span>
              )}
            </div>

            <button
              onClick={() => setShowAddUserModal(true)}
              className="flex items-center space-x-1.5 px-3.5 py-1.5 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-xs font-semibold text-white transition active:scale-95 shadow-md shadow-indigo-600/20 cursor-pointer"
            >
              <Plus className="h-4 w-4" />
              <span>新建系统用户</span>
            </button>
          </div>

          {/* User Table */}
          <div className="bg-slate-900/50 border border-slate-800 rounded-2xl overflow-hidden shadow-xl">
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="bg-slate-950/80 border-b border-slate-800 text-slate-400 uppercase font-semibold text-[11px]">
                  <tr>
                    <th className="px-5 py-3">用户名称</th>
                    <th className="px-5 py-3">角色权限</th>
                    <th className="px-5 py-3">账号状态</th>
                    <th className="px-5 py-3">注册时间</th>
                    <th className="px-5 py-3 text-right">操作管理</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/60">
                  {usersLoading || list.failure || totalUsers === 0 ? (
                    <tr>
                      <td colSpan={5} className="py-12 text-center text-slate-500">
                        {usersLoading ? '正在加载用户列表…' : list.failure ? (
                          <span role="alert">用户列表加载失败，{list.failure} <button onClick={list.refresh} className="text-indigo-300 underline">重试</button></span>
                        ) : '未找到符合条件的用户'}
                      </td>
                    </tr>
                  ) : (
                    pagedUsers.map((u) => {
                      const isSelf = currentUser?.id === u.id;
                      return (
                        <tr key={u.id} className="hover:bg-slate-800/30 transition">
                          <td className="px-5 py-3.5 font-medium text-slate-200 flex items-center space-x-2.5">
                            <div className="h-7 w-7 rounded-xl bg-slate-800 flex items-center justify-center text-indigo-400 font-bold uppercase text-xs">
                              {u.username[0]}
                            </div>
                            <div>
                              <span>{u.username}</span>
                              {isSelf && (
                                <span className="ml-2 px-1.5 py-0.2 rounded bg-indigo-500/20 text-indigo-400 text-[10px]">
                                  当前账号
                                </span>
                              )}
                            </div>
                          </td>

                          <td className="px-5 py-3.5">
                            {u.role === 'admin' ? (
                              <span className="px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-indigo-500/10 text-indigo-400 border border-indigo-500/30">
                                系统管理员
                              </span>
                            ) : (
                              <span className="px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-slate-800 text-slate-400 border border-slate-700">
                                普通用户
                              </span>
                            )}
                          </td>

                          <td className="px-5 py-3.5">
                            {u.status === 1 ? (
                              <span className="inline-flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-emerald-500/10 text-emerald-400 border border-emerald-500/30">
                                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400 animate-pulse" />
                                <span>正常可用</span>
                              </span>
                            ) : (
                              <span className="inline-flex items-center space-x-1 px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-rose-500/10 text-rose-400 border border-rose-500/30">
                                <span className="h-1.5 w-1.5 rounded-full bg-rose-400" />
                                <span>已被封禁</span>
                              </span>
                            )}
                          </td>

                          <td className="px-5 py-3.5 text-slate-400 font-mono text-[11px]">
                            {new Date(u.createdAt).toLocaleString()}
                          </td>

                          <td className="px-5 py-3.5 text-right space-x-2">
                            {/* Toggle Status */}
                            <button
                              disabled={isSelf}
                              onClick={() => handleToggleUserStatus(u)}
                              className={`p-1.5 rounded-lg border text-xs transition active:scale-95 ${
                                isSelf
                                  ? 'opacity-30 cursor-not-allowed border-transparent'
                                  : u.status === 1
                                  ? 'border-slate-800 hover:border-rose-500 text-slate-400 hover:text-rose-400 hover:bg-rose-500/10 cursor-pointer'
                                  : 'border-slate-800 hover:border-emerald-500 text-slate-400 hover:text-emerald-400 hover:bg-emerald-500/10 cursor-pointer'
                              }`}
                              title={u.status === 1 ? '禁用用户' : '解禁用户'}
                            >
                              {u.status === 1 ? (
                                <UserX className="h-3.5 w-3.5" />
                              ) : (
                                <UserCheck className="h-3.5 w-3.5" />
                              )}
                            </button>

                            {/* Toggle Role */}
                            <button
                              disabled={isSelf}
                              onClick={() => handleToggleUserRole(u)}
                              className={`p-1.5 rounded-lg border border-slate-800 text-slate-400 transition active:scale-95 ${
                                isSelf
                                  ? 'opacity-30 cursor-not-allowed'
                                  : 'hover:text-indigo-400 hover:border-indigo-500 hover:bg-indigo-500/10 cursor-pointer'
                              }`}
                              title={u.role === 'admin' ? '降级为普通用户' : '提升为管理员'}
                            >
                              <ShieldCheck className="h-3.5 w-3.5" />
                            </button>

                            {/* Reset Password */}
                            <button
                              onClick={() => {
                                setResetTargetUser(u);
                                setResetPasswordVal('');
                              }}
                              className="p-1.5 rounded-lg border border-slate-800 text-slate-400 hover:text-amber-400 hover:border-amber-500 hover:bg-amber-500/10 transition active:scale-95 cursor-pointer"
                              title="重置用户密码"
                            >
                              <KeyRound className="h-3.5 w-3.5" />
                            </button>

                            {/* Delete User */}
                            <button
                              disabled={isSelf}
                              onClick={() => handleDeleteUser(u)}
                              className={`p-1.5 rounded-lg border border-slate-800 text-slate-400 transition active:scale-95 ${
                                isSelf
                                  ? 'opacity-30 cursor-not-allowed'
                                  : 'hover:text-rose-400 hover:border-rose-500 hover:bg-rose-500/10 cursor-pointer'
                              }`}
                              title="删除用户"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>

            {/* Table pagination & count footer */}
            {!usersLoading && totalUsers > 0 && (
              <div className="flex flex-col sm:flex-row items-center justify-between px-5 py-3 border-t border-slate-800/80 bg-slate-950/40 text-xs text-slate-400 gap-2">
                <div>
                  显示第 <strong className="text-white font-mono">{(currentSafeUserPage - 1) * userPageSize + 1}</strong> 到{' '}
                  <strong className="text-white font-mono">
                    {Math.min(currentSafeUserPage * userPageSize, totalUsers)}
                  </strong> 位用户，共 <strong className="text-white font-mono">{totalUsers}</strong> 位
                </div>

                {totalUserPages > 1 && (
                  <div className="flex items-center space-x-1.5">
                    <button
                      disabled={currentSafeUserPage <= 1}
                      onClick={() => setUserPage(currentSafeUserPage - 1)}
                      className={`flex items-center space-x-1 px-2.5 py-1 rounded-lg border text-xs transition ${
                        currentSafeUserPage <= 1
                          ? 'border-slate-800 text-slate-600 cursor-not-allowed'
                          : 'border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white'
                      }`}
                    >
                      <ChevronLeft className="h-3.5 w-3.5" />
                      <span>上一页</span>
                    </button>

                    <span className="px-2 font-mono text-[11px] text-slate-300">
                      {currentSafeUserPage} / {totalUserPages}
                    </span>

                    <button
                      disabled={currentSafeUserPage >= totalUserPages}
                      onClick={() => setUserPage(currentSafeUserPage + 1)}
                      className={`flex items-center space-x-1 px-2.5 py-1 rounded-lg border text-xs transition ${
                        currentSafeUserPage >= totalUserPages
                          ? 'border-slate-800 text-slate-600 cursor-not-allowed'
                          : 'border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white'
                      }`}
                    >
                      <span>下一页</span>
                      <ChevronRight className="h-3.5 w-3.5" />
                    </button>
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Add User Modal */}
      {showAddUserModal && (
        <div
          onClick={(e) => {
            if (e.target === e.currentTarget && !addLoading) {
              setShowAddUserModal(false);
            }
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
        >
          <div className="relative w-full max-w-md bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] overflow-hidden p-6 space-y-4 scale-100 animate-in zoom-in-95 duration-200">
            <div className="flex items-center justify-between pb-3 border-b border-slate-800/80">
              <div className="flex items-center space-x-2.5">
                <div className="p-1.5 rounded-xl bg-indigo-500/15 border border-indigo-500/30 text-indigo-400 shadow-sm shadow-indigo-500/20">
                  <Plus className="h-4 w-4" />
                </div>
                <h3 className="text-base font-bold text-white tracking-wide">新建系统用户</h3>
              </div>
              <button
                onClick={() => setShowAddUserModal(false)}
                disabled={addLoading}
                className="p-1.5 rounded-xl text-slate-400 hover:text-white hover:bg-slate-800/80 transition active:scale-95 cursor-pointer disabled:opacity-50"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <form onSubmit={handleCreateUser} className="space-y-4 text-xs">
              <div className="space-y-1.5">
                <label className="text-slate-300 font-medium block">用户名</label>
                <input
                  type="text"
                  required
                  value={newUsername}
                  onChange={(e) => setNewUsername(e.target.value)}
                  placeholder="请输入用户名..."
                  className="w-full px-3.5 py-2.5 bg-slate-950 border border-slate-800 rounded-xl text-white focus:outline-none focus:border-indigo-500 focus:ring-1 focus:ring-indigo-500 transition"
                />
              </div>

              <div className="space-y-1.5">
                <label className="text-slate-300 font-medium block">初始密码</label>
                <input
                  type="password"
                  required
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  placeholder="至少 6 位..."
                  className="w-full px-3.5 py-2.5 bg-slate-950 border border-slate-800 rounded-xl text-white focus:outline-none focus:border-indigo-500 focus:ring-1 focus:ring-indigo-500 transition"
                />
              </div>

              <div className="space-y-1.5">
                <label className="text-slate-300 font-medium block">分配角色</label>
                <select
                  value={newRole}
                  onChange={(e) => setNewRole(e.target.value as UserRole)}
                  className="w-full px-3 py-2.5 bg-slate-950 border border-slate-800 rounded-xl text-white focus:outline-none focus:border-indigo-500 cursor-pointer transition"
                >
                  <option value="user">普通用户 (支持搜索和下载)</option>
                  <option value="admin">系统管理员 (全权管理系统)</option>
                </select>
              </div>

              <div className="pt-2 flex justify-end space-x-3 border-t border-slate-800/80">
                <button
                  type="button"
                  onClick={() => setShowAddUserModal(false)}
                  disabled={addLoading}
                  className="px-4 py-2 rounded-xl bg-slate-800/90 text-slate-300 hover:text-white hover:bg-slate-700/80 border border-slate-700/60 font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={addLoading}
                  className="px-5 py-2 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-white font-semibold transition active:scale-95 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40 border border-indigo-500/30 flex items-center space-x-1.5 cursor-pointer disabled:opacity-50"
                >
                  {addLoading && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  <span>创建用户</span>
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Reset Password Modal */}
      {resetTargetUser && (
        <div
          onClick={(e) => {
            if (e.target === e.currentTarget && !resetLoading) {
              setResetTargetUser(null);
            }
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
        >
          <div className="relative w-full max-w-md bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-amber-500/30 shadow-[0_12px_45px_-10px_rgba(245,158,11,0.3)] overflow-hidden p-6 space-y-4 scale-100 animate-in zoom-in-95 duration-200">
            <div className="flex items-center justify-between pb-3 border-b border-slate-800/80">
              <div className="flex items-center space-x-2.5">
                <div className="p-1.5 rounded-xl bg-amber-500/15 border border-amber-500/30 text-amber-400 shadow-sm shadow-amber-500/20">
                  <KeyRound className="h-4 w-4" />
                </div>
                <h3 className="text-base font-bold text-white tracking-wide">重置用户密码</h3>
              </div>
              <button
                onClick={() => setResetTargetUser(null)}
                disabled={resetLoading}
                className="p-1.5 rounded-xl text-slate-400 hover:text-white hover:bg-slate-800/80 transition active:scale-95 cursor-pointer disabled:opacity-50"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <form onSubmit={handleResetPassword} className="space-y-4 text-xs">
              <p className="text-slate-400 leading-relaxed">
                正在为用户 <strong className="text-white">「{resetTargetUser.username}」</strong> 设置新登录密码：
              </p>

              <div className="space-y-1.5">
                <label className="text-slate-300 font-medium block">新登录密码</label>
                <input
                  type="password"
                  required
                  value={resetPasswordVal}
                  onChange={(e) => setResetPasswordVal(e.target.value)}
                  placeholder="至少 6 位..."
                  className="w-full px-3.5 py-2.5 bg-slate-950 border border-slate-800 rounded-xl text-white focus:outline-none focus:border-indigo-500 focus:ring-1 focus:ring-indigo-500 transition"
                />
              </div>

              <div className="pt-2 flex justify-end space-x-3 border-t border-slate-800/80">
                <button
                  type="button"
                  onClick={() => setResetTargetUser(null)}
                  disabled={resetLoading}
                  className="px-4 py-2 rounded-xl bg-slate-800/90 text-slate-300 hover:text-white hover:bg-slate-700/80 border border-slate-700/60 font-medium transition active:scale-95 cursor-pointer disabled:opacity-50"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={resetLoading}
                  className="px-5 py-2 rounded-xl bg-gradient-to-r from-amber-600 to-orange-600 hover:from-amber-500 hover:to-orange-500 text-white font-semibold transition active:scale-95 shadow-lg shadow-amber-600/30 hover:shadow-amber-600/40 border border-amber-500/30 flex items-center space-x-1.5 cursor-pointer disabled:opacity-50"
                >
                  {resetLoading && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  <span>确认重置</span>
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Delete User Confirm Modal */}
      <ConfirmModal
        isOpen={deleteTargetUser !== null}
        title="删除用户确认"
        message={`确定要彻底删除用户「${deleteTargetUser?.username}」吗？该用户的所有个人配置和下载记录将被永久移除，此操作无法撤销！`}
        confirmText="确认删除"
        type="danger"
        loading={deleteLoading}
        onConfirm={confirmDeleteUser}
        onClose={() => setDeleteTargetUser(null)}
      />
    </div>
  );
};
