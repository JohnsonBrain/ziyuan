import { getErrorMessage } from '../utils/error';
import React, { useEffect, useState } from 'react';
import {
  Settings,
  Save,
  CheckCircle2,
  AlertCircle,
  Info,
  HardDrive,
  UserPlus,
  ShieldAlert,
  Trash2,
  RefreshCw,
  Database,
  Gauge,
  Download,
  Zap,
  Loader2,
} from 'lucide-react';
import { Settings as SettingsType, SystemInfo, TempStats } from '../types';
import { api } from '../services/api';
import { useToast } from '../components/Toast';
import { ConfirmModal } from '../components/ConfirmModal';

export const SettingsPage: React.FC = () => {
  const { success, error } = useToast();
  const [settings, setSettings] = useState<SettingsType>({
    downloadDir: './downloads',
    maxConcurrentTasks: 3,
    maxThreadsPerTask: 8,
    enableFFmpeg: true,
    ffmpegPath: 'ffmpeg',
    allowRegistration: true,
    minFreeDiskGB: 1,
    maxDownloadSpeedMB: 0,
  });

  const [systemInfo, setSystemInfo] = useState<SystemInfo | null>(null);
  const [tempStats, setTempStats] = useState<TempStats | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [cleaningTemp, setCleaningTemp] = useState(false);
  const [showCleanConfirm, setShowCleanConfirm] = useState(false);
  const [vacuuming, setVacuuming] = useState(false);
  const [backingUp, setBackingUp] = useState(false);
  const [testingFFmpeg, setTestingFFmpeg] = useState(false);
  const [ffmpegTestResult, setFfmpegTestResult] = useState<{
    success: boolean;
    version?: string;
    message: string;
  } | null>(null);

  const handleTestFFmpeg = async () => {
    setTestingFFmpeg(true);
    setFfmpegTestResult(null);
    try {
      const res = await api.testFFmpeg(settings.ffmpegPath);
      setFfmpegTestResult({
        success: true,
        version: res.version,
        message: res.version ? `探测就绪: ${res.version}` : 'FFmpeg 测试成功，环境就绪',
      });
      success('FFmpeg 路径测试成功！');
      // Refresh system info card to sync readiness badge
      const info = await api.getSystemInfo();
      setSystemInfo(info);
    } catch (err) {
      setFfmpegTestResult({
        success: false,
        message: getErrorMessage(err) || 'FFmpeg 执行失败，请检查路径',
      });
      error(`FFmpeg 测试失败: ${getErrorMessage(err) || err}`);
    } finally {
      setTestingFFmpeg(false);
    }
  };

  const [testingDir, setTestingDir] = useState(false);
  const [dirTestResult, setDirTestResult] = useState<{
    success: boolean;
    availableFormat?: string;
    absPath?: string;
    message: string;
  } | null>(null);

  const handleTestDir = async () => {
    setTestingDir(true);
    setDirTestResult(null);
    try {
      const res = await api.testDirectory(settings.downloadDir);
      setDirTestResult({
        success: true,
        availableFormat: res.availableFormat,
        absPath: res.absPath,
        message: `目录权限验证通过！可用空间: ${res.availableFormat || '充足'}${res.absPath ? ` (${res.absPath})` : ''}`,
      });
      success('目录写入权限探测成功！');
      const info = await api.getSystemInfo();
      setSystemInfo(info);
    } catch (err) {
      setDirTestResult({
        success: false,
        message: getErrorMessage(err) || '目录无写入权限或路径无效',
      });
      error(`目录探测失败: ${getErrorMessage(err) || err}`);
    } finally {
      setTestingDir(false);
    }
  };

  const fetchTempStats = async () => {
    try {
      const stats = await api.getTempStats();
      setTempStats(stats);
    } catch (err) {
      console.warn('获取分片缓存统计失败:', err);
    }
  };

  useEffect(() => {
    Promise.all([api.getSettings(), api.getSystemInfo(), api.getTempStats().catch(() => null)])
      .then(([s, info, tStats]) => {
        setSettings(s);
        setSystemInfo(info);
        if (tStats) setTempStats(tStats);
      })
      .catch((err) => {
        error(`加载系统配置失败: ${getErrorMessage(err) || err}`);
      })
      .finally(() => setLoading(false));
  }, [error]);

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      await api.updateSettings(settings);
      setSaved(true);
      success('系统与下载配置保存成功！');
      setTimeout(() => setSaved(false), 3000);
      // Refresh system info to reflect new downloadDir disk space if changed
      const info = await api.getSystemInfo();
      setSystemInfo(info);
    } catch (err) {
      error(`保存设置失败: ${getErrorMessage(err) || err}`);
    } finally {
      setSaving(false);
    }
  };

  const executeCleanTemp = async (cleanAll: boolean) => {
    setCleaningTemp(true);
    setShowCleanConfirm(false);
    try {
      const res = await api.cleanTemp(cleanAll);
      success(`清理完成！已移除 ${res.cleanedFolders} 个临时目录，释放 ${res.cleanedFormat || res.freedFormat || '0 B'} 空间`);
      await fetchTempStats();
      const newInfo = await api.getSystemInfo();
      setSystemInfo(newInfo);
    } catch (err) {
      error(`清理分片缓存失败: ${getErrorMessage(err) || err}`);
    } finally {
      setCleaningTemp(false);
    }
  };

  const handleCleanTemp = (cleanAll: boolean) => {
    if (cleanAll) {
      setShowCleanConfirm(true);
      return;
    }
    executeCleanTemp(false);
  };

  const handleVacuumDatabase = async () => {
    setVacuuming(true);
    try {
      const res = await api.vacuumDatabase();
      success(
        `数据库整理完成！释放了 ${res.freedFormat} 空间（压缩前: ${res.sizeBeforeFormat} -> 当前: ${res.sizeAfterFormat}）`
      );
      const newInfo = await api.getSystemInfo();
      setSystemInfo(newInfo);
    } catch (err) {
      error(`数据库整理失败: ${getErrorMessage(err) || err}`);
    } finally {
      setVacuuming(false);
    }
  };

  const handleDownloadBackup = async () => {
    setBackingUp(true);
    try {
      const blob = await api.backupDatabase();
      const url = window.URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      const now = new Date();
      const dateStr = `${now.getFullYear()}${String(now.getMonth() + 1).padStart(2, '0')}${String(
        now.getDate()
      ).padStart(2, '0')}_${String(now.getHours()).padStart(2, '0')}${String(
        now.getMinutes()
      ).padStart(2, '0')}`;
      a.download = `ziyuan-backup-${dateStr}.db`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      // Slow browsers may not have started reading the blob yet at 1s.
      setTimeout(() => window.URL.revokeObjectURL(url), 60000);
      success('数据库热备份生成并下载成功！');
    } catch (err) {
      error(`导出数据库备份失败: ${getErrorMessage(err) || err}`);
    } finally {
      setBackingUp(false);
    }
  };

  if (loading) {
    return <div className="py-20 text-center text-sm text-slate-500">加载系统配置中...</div>;
  }

  const disk = systemInfo?.diskSpace;
  const isDiskLow =
    disk &&
    settings.minFreeDiskGB &&
    settings.minFreeDiskGB > 0 &&
    disk.availableBytes < settings.minFreeDiskGB * 1024 * 1024 * 1024;

  return (
    <div className="max-w-3xl mx-auto space-y-6">
      {/* Header */}
      <div className="pb-4 border-b border-slate-800">
        <h2 className="text-xl font-bold text-white flex items-center space-x-2">
          <Settings className="h-6 w-6 text-indigo-400" />
          <span>系统与下载参数设置</span>
        </h2>
        <p className="text-xs text-slate-400 mt-1">
          配置本地流媒体下载路径、分片并发协程、磁盘安全防护及临时缓存清理策略
        </p>
      </div>

      {/* System Status & Disk Card */}
      <div className="bg-slate-900 border border-slate-800 rounded-2xl p-5 space-y-4">
        <div className="text-xs font-semibold text-slate-300 flex items-center justify-between">
          <div className="flex items-center space-x-1.5">
            <Info className="h-4 w-4 text-indigo-400" />
            <span>运行环境与存储健康探测</span>
          </div>
          {disk && (
            <span
              className={`text-[11px] px-2 py-0.5 rounded-full font-medium ${
                isDiskLow
                  ? 'bg-rose-500/10 text-rose-400 border border-rose-500/30'
                  : disk.usagePercent > 85
                  ? 'bg-amber-500/10 text-amber-400 border border-amber-500/30'
                  : 'bg-emerald-500/10 text-emerald-400 border border-emerald-500/30'
              }`}
            >
              {isDiskLow
                ? '⚠️ 磁盘剩余不足防护阈值'
                : disk.usagePercent > 85
                ? '存储容量较满'
                : '存储空间健康'}
            </span>
          )}
        </div>

        {/* Disk Space Progress Bar */}
        {disk && (
          <div className="bg-slate-950 p-4 rounded-xl border border-slate-800/80 space-y-2.5">
            <div className="flex items-center justify-between text-xs">
              <div className="flex items-center space-x-2">
                <HardDrive className="h-4 w-4 text-indigo-400" />
                <span className="font-semibold text-slate-200">下载磁盘分区容量</span>
              </div>
              <div className="text-slate-400 space-x-2 font-mono text-[11px]">
                <span>
                  可用: <strong className="text-emerald-400">{disk.availableFormat}</strong>
                </span>
                <span>/</span>
                <span>
                  总计: <strong className="text-slate-200">{disk.totalFormat}</strong>
                </span>
                <span>(已用 {disk.usagePercent.toFixed(1)}%)</span>
              </div>
            </div>

            <div className="w-full bg-slate-900 h-2.5 rounded-full overflow-hidden border border-slate-800">
              <div
                className={`h-full transition-all duration-500 ${
                  disk.usagePercent > 90
                    ? 'bg-rose-500'
                    : disk.usagePercent > 75
                    ? 'bg-amber-500'
                    : 'bg-emerald-500'
                }`}
                style={{ width: `${Math.min(100, Math.max(0, disk.usagePercent))}%` }}
              />
            </div>

            {isDiskLow && (
              <p className="text-[11px] text-rose-400 flex items-center space-x-1 pt-1">
                <ShieldAlert className="h-3.5 w-3.5 shrink-0" />
                <span>
                  当前分区可用空间已低于系统安全防护阈值 ({settings.minFreeDiskGB} GB)，新下载任务与合流操作将被自动限制。
                </span>
              </p>
            )}
          </div>
        )}

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
          <div className="bg-slate-950 p-3 rounded-xl border border-slate-800/80 flex items-center justify-between">
            <span className="text-slate-400">FFmpeg 转码环境:</span>
            {systemInfo?.hasFFmpeg ? (
              <span className="text-emerald-400 font-semibold flex items-center space-x-1">
                <CheckCircle2 className="h-3.5 w-3.5" />
                <span>已检测就绪 (自动封装 MP4)</span>
              </span>
            ) : (
              <span className="text-amber-400 font-semibold flex items-center space-x-1">
                <AlertCircle className="h-3.5 w-3.5" />
                <span>未检测到 (将生成原生 TS 视频)</span>
              </span>
            )}
          </div>

          <div className="bg-slate-950 p-3 rounded-xl border border-slate-800/80 flex items-center justify-between">
            <span className="text-slate-400">下载根目录:</span>
            <span className="text-slate-200 font-mono truncate max-w-[180px]" title={settings.downloadDir}>
              {settings.downloadDir}
            </span>
          </div>
        </div>
      </div>

      {/* Temp Segments GC & Maintenance Card */}
      <div className="bg-slate-900 border border-slate-800 rounded-2xl p-5 space-y-4">
        <div className="flex items-center justify-between pb-3 border-b border-slate-800/80">
          <div className="flex items-center space-x-2">
            <Trash2 className="h-4 w-4 text-indigo-400" />
            <div>
              <h3 className="text-xs font-semibold text-white">分片缓存与存储空间优化</h3>
              <p className="text-[11px] text-slate-400">
                管理 M3U8 分片临时下载目录 (.temp) 及清理无引用孤立碎片
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={() => {
              fetchTempStats();
              api.getSystemInfo().then(setSystemInfo);
            }}
            disabled={cleaningTemp}
            className="flex items-center space-x-1 px-2.5 py-1.5 rounded-lg bg-slate-950 border border-slate-800 hover:bg-slate-800 text-slate-300 text-xs transition"
            title="刷新缓存统计"
          >
            <RefreshCw className={`h-3 w-3 ${cleaningTemp ? 'animate-spin' : ''}`} />
            <span>刷新</span>
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
          <div className="bg-slate-950 p-3.5 rounded-xl border border-slate-800/80 space-y-1">
            <div className="text-slate-400 flex items-center justify-between">
              <span>分片缓存目录数</span>
              <span className="font-semibold text-slate-200">{tempStats?.totalFolders ?? 0} 个</span>
            </div>
            <div className="text-slate-400 flex items-center justify-between">
              <span>总占用磁盘空间</span>
              <span className="font-mono font-semibold text-indigo-400">{tempStats?.totalFormat ?? '0 B'}</span>
            </div>
            <p className="text-[10px] text-slate-500 pt-1 border-t border-slate-800/60">
              包含所有进行中、暂停及待合成任务的分片数据
            </p>
          </div>

          <div className="bg-slate-950 p-3.5 rounded-xl border border-slate-800/80 space-y-1">
            <div className="text-slate-400 flex items-center justify-between">
              <span>孤立残留碎片目录</span>
              <span className={`font-semibold ${(tempStats?.orphanedFolders ?? 0) > 0 ? 'text-amber-400' : 'text-emerald-400'}`}>
                {tempStats?.orphanedFolders ?? 0} 个
              </span>
            </div>
            <div className="text-slate-400 flex items-center justify-between">
              <span>孤立碎片可释放大小</span>
              <span className="font-mono font-semibold text-amber-400">{tempStats?.orphanedFormat ?? '0 B'}</span>
            </div>
            <p className="text-[10px] text-slate-500 pt-1 border-t border-slate-800/60">
              对应任务已被删除或合成完毕后未完全清理的历史残留
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-end gap-2.5 pt-1">
          <button
            type="button"
            onClick={handleDownloadBackup}
            disabled={backingUp}
            className="flex items-center space-x-1.5 px-4 py-2 rounded-xl text-xs font-semibold bg-emerald-600/20 text-emerald-400 hover:bg-emerald-600/30 border border-emerald-500/30 transition cursor-pointer"
            title="在线热备份并导出 SQLite 数据库文件 (包含全部任务与系统配置)"
          >
            <Download className={`h-3.5 w-3.5 ${backingUp ? 'animate-bounce' : ''}`} />
            <span>{backingUp ? '正在导出备份...' : '导出数据库热备份'}</span>
          </button>

          <button
            type="button"
            onClick={handleVacuumDatabase}
            disabled={vacuuming}
            className="flex items-center space-x-1.5 px-4 py-2 rounded-xl text-xs font-semibold bg-indigo-600/20 text-indigo-400 hover:bg-indigo-600/30 border border-indigo-500/30 transition cursor-pointer"
            title="执行 SQLite VACUUM，收缩空闲页面并优化 B-Tree 索引碎片"
          >
            <Database className={`h-3.5 w-3.5 ${vacuuming ? 'animate-spin' : ''}`} />
            <span>{vacuuming ? '正在整理压缩数据库...' : '数据库整理瘦身 (VACUUM)'}</span>
          </button>

          <button
            type="button"
            onClick={() => handleCleanTemp(false)}
            disabled={cleaningTemp || (tempStats?.orphanedFolders ?? 0) === 0}
            className={`flex items-center space-x-1.5 px-4 py-2 rounded-xl text-xs font-semibold transition ${
              (tempStats?.orphanedFolders ?? 0) > 0
                ? 'bg-amber-600/20 text-amber-400 hover:bg-amber-600/30 border border-amber-500/30'
                : 'bg-slate-950 text-slate-500 border border-slate-800 cursor-not-allowed opacity-60'
            }`}
          >
            <Trash2 className="h-3.5 w-3.5" />
            <span>一键清理孤立残留分片 (推荐)</span>
          </button>

          <button
            type="button"
            onClick={() => handleCleanTemp(true)}
            disabled={cleaningTemp || (tempStats?.totalFolders ?? 0) === 0}
            className={`flex items-center space-x-1.5 px-4 py-2 rounded-xl text-xs font-semibold transition ${
              (tempStats?.totalFolders ?? 0) > 0
                ? 'bg-rose-600/20 text-rose-400 hover:bg-rose-600/30 border border-rose-500/30'
                : 'bg-slate-950 text-slate-500 border border-slate-800 cursor-not-allowed opacity-60'
            }`}
          >
            <AlertCircle className="h-3.5 w-3.5" />
            <span>清空所有未完成分片缓存</span>
          </button>
        </div>
      </div>

      {/* Settings Form */}
      <form onSubmit={handleSave} className="bg-slate-900 border border-slate-800 rounded-2xl p-6 space-y-5">
        <div>
          <div className="flex items-center justify-between mb-1.5">
            <label className="text-xs font-semibold text-slate-300">
              本地下载目录 (绝对路径或相对路径)
            </label>
            <button
              type="button"
              onClick={handleTestDir}
              disabled={testingDir}
              className="flex items-center space-x-1.5 px-3 py-1 rounded-lg bg-indigo-600/20 hover:bg-indigo-600/30 text-indigo-400 border border-indigo-500/30 text-xs font-medium transition disabled:opacity-50"
            >
              {testingDir ? (
                <>
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  <span>正在探测...</span>
                </>
              ) : (
                <>
                  <HardDrive className="h-3.5 w-3.5" />
                  <span>测试目录权限</span>
                </>
              )}
            </button>
          </div>
          <input
            type="text"
            value={settings.downloadDir}
            onChange={(e) => {
              setSettings({ ...settings, downloadDir: e.target.value });
              setDirTestResult(null);
            }}
            className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-100 font-mono focus:outline-none focus:border-indigo-500"
          />
          {dirTestResult && (
            <div
              className={`mt-2 p-2.5 rounded-xl border text-xs flex items-center space-x-2 ${
                dirTestResult.success
                  ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-300'
                  : 'bg-rose-500/10 border-rose-500/30 text-rose-300'
              }`}
            >
              {dirTestResult.success ? (
                <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-400" />
              ) : (
                <AlertCircle className="h-4 w-4 shrink-0 text-rose-400" />
              )}
              <span className="truncate">{dirTestResult.message}</span>
            </div>
          )}
          <span className="text-[11px] text-slate-500 mt-1 block">
            下载的视频将保存在该目录下，通过浏览器可直接在线串流预览或播放
          </span>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
          <div>
            <label className="block text-xs font-semibold text-slate-300 mb-1.5">
              最大同时下载任务数 (1 ~ 10)
            </label>
            <input
              type="number"
              min="1"
              max="10"
              value={settings.maxConcurrentTasks}
              onChange={(e) =>
                setSettings({ ...settings, maxConcurrentTasks: parseInt(e.target.value) || 1 })
              }
              className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2 text-xs text-slate-100 focus:outline-none focus:border-indigo-500"
            />
          </div>

          <div>
            <label className="block text-xs font-semibold text-slate-300 mb-1.5">
              分片并发协程数 (2 ~ 32)
            </label>
            <input
              type="number"
              min="2"
              max="32"
              value={settings.maxThreadsPerTask}
              onChange={(e) =>
                setSettings({ ...settings, maxThreadsPerTask: parseInt(e.target.value) || 2 })
              }
              className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2 text-xs text-slate-100 focus:outline-none focus:border-indigo-500"
            />
            <span className="text-[11px] text-slate-500 mt-1 block">
              针对 M3U8 分片并发拉取，推荐 8 ~ 16
            </span>
          </div>

          <div>
            <label className="block text-xs font-semibold text-slate-300 mb-1.5 flex items-center space-x-1">
              <ShieldAlert className="h-3.5 w-3.5 text-amber-400" />
              <span>磁盘安全防护阈值 (GB)</span>
            </label>
            <input
              type="number"
              min="0"
              max="500"
              value={settings.minFreeDiskGB ?? 1}
              onChange={(e) =>
                setSettings({ ...settings, minFreeDiskGB: Math.max(0, parseInt(e.target.value) || 0) })
              }
              className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2 text-xs text-slate-100 focus:outline-none focus:border-indigo-500"
            />
            <div className="flex flex-wrap gap-1.5 mt-2">
              {[
                { label: '不限制', value: 0 },
                { label: '1 GB', value: 1 },
                { label: '5 GB', value: 5 },
                { label: '10 GB', value: 10 },
                { label: '20 GB', value: 20 },
              ].map((preset) => (
                <button
                  key={preset.value}
                  type="button"
                  onClick={() => setSettings({ ...settings, minFreeDiskGB: preset.value })}
                  className={`px-2 py-0.5 rounded text-[10px] font-medium transition-colors ${
                    (settings.minFreeDiskGB ?? 1) === preset.value
                      ? 'bg-indigo-600 text-white font-semibold'
                      : 'bg-slate-800/80 text-slate-400 hover:text-slate-200 hover:bg-slate-700/80'
                  }`}
                >
                  {preset.label}
                </button>
              ))}
            </div>
            <span className="text-[11px] text-slate-500 mt-1 block">
              低于此值自动拦截新任务，设 0 不限制
            </span>
          </div>

          <div>
            <label className="block text-xs font-semibold text-slate-300 mb-1.5 flex items-center space-x-1">
              <Gauge className="h-3.5 w-3.5 text-indigo-400" />
              <span>全局下载限速 (MB/s)</span>
            </label>
            <input
              type="number"
              step="0.5"
              min="0"
              max="500"
              value={settings.maxDownloadSpeedMB ?? 0}
              onChange={(e) =>
                setSettings({
                  ...settings,
                  maxDownloadSpeedMB: Math.max(0, parseFloat(e.target.value) || 0),
                })
              }
              className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2 text-xs text-slate-100 focus:outline-none focus:border-indigo-500"
            />
            <div className="flex flex-wrap gap-1.5 mt-2">
              {[
                { label: '不限速', value: 0 },
                { label: '5 MB/s', value: 5 },
                { label: '10 MB/s', value: 10 },
                { label: '20 MB/s', value: 20 },
                { label: '50 MB/s', value: 50 },
              ].map((preset) => (
                <button
                  key={preset.value}
                  type="button"
                  onClick={() => setSettings({ ...settings, maxDownloadSpeedMB: preset.value })}
                  className={`px-2 py-0.5 rounded text-[10px] font-medium transition-colors ${
                    (settings.maxDownloadSpeedMB ?? 0) === preset.value
                      ? 'bg-indigo-600 text-white font-semibold'
                      : 'bg-slate-800/80 text-slate-400 hover:text-slate-200 hover:bg-slate-700/80'
                  }`}
                >
                  {preset.label}
                </button>
              ))}
            </div>
            <span className="text-[11px] text-slate-500 mt-1 block">
              设 0 为不限速，设定后全局并发带宽受控
            </span>
          </div>
        </div>

        <div className="pt-2 border-t border-slate-800/80 space-y-4">
          <div className="flex items-center justify-between">
            <div>
              <span className="text-xs font-semibold text-slate-300 block">优先启用 FFmpeg 转封装 MP4</span>
              <span className="text-[11px] text-slate-500">
                开启后，所有 TS 分片下载完成后调用 FFmpeg 极速合成为标准 MP4
              </span>
            </div>
            <input
              type="checkbox"
              checked={settings.enableFFmpeg}
              onChange={(e) => setSettings({ ...settings, enableFFmpeg: e.target.checked })}
              className="h-4 w-4 rounded bg-slate-950 border-slate-700 text-indigo-600 focus:ring-0"
            />
          </div>

          <div>
            <div className="flex items-center justify-between mb-1.5">
              <label className="text-xs font-semibold text-slate-300">
                FFmpeg 执行路径
              </label>
              <button
                type="button"
                onClick={handleTestFFmpeg}
                disabled={testingFFmpeg}
                className="flex items-center space-x-1 px-2.5 py-1 rounded-lg bg-indigo-600/20 hover:bg-indigo-600/30 text-indigo-400 border border-indigo-500/30 text-xs font-medium transition cursor-pointer"
                title="即时验证该路径下的 FFmpeg 是否可被系统执行并抓取版本"
              >
                {testingFFmpeg ? (
                  <Loader2 className="h-3 w-3 animate-spin" />
                ) : (
                  <Zap className="h-3 w-3" />
                )}
                <span>{testingFFmpeg ? '测试中...' : '测试路径连通性'}</span>
              </button>
            </div>
            <input
              type="text"
              value={settings.ffmpegPath}
              onChange={(e) => {
                setSettings({ ...settings, ffmpegPath: e.target.value });
                setFfmpegTestResult(null);
              }}
              placeholder="ffmpeg 或完整路径如 G:\Tools\ffmpeg\bin\ffmpeg.exe"
              className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2 text-xs text-slate-100 font-mono focus:outline-none focus:border-indigo-500"
            />
            {ffmpegTestResult && (
              <div
                className={`mt-2 p-2.5 rounded-xl border text-xs flex items-center space-x-2 animate-in fade-in duration-200 ${
                  ffmpegTestResult.success
                    ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-300'
                    : 'bg-rose-500/10 border-rose-500/30 text-rose-300'
                }`}
              >
                {ffmpegTestResult.success ? (
                  <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-400" />
                ) : (
                  <AlertCircle className="h-4 w-4 shrink-0 text-rose-400" />
                )}
                <span className="font-mono truncate">{ffmpegTestResult.message}</span>
              </div>
            )}
          </div>
        </div>

        {/* Global Access & Registration Policy */}
        <div className="pt-4 border-t border-slate-800/80 space-y-3">
          <div className="flex items-center justify-between">
            <div>
              <div className="flex items-center space-x-1.5">
                <UserPlus className="h-4 w-4 text-indigo-400" />
                <span className="text-xs font-semibold text-slate-300">开放公开用户注册</span>
              </div>
              <span className="text-[11px] text-slate-500 mt-0.5 block">
                开启时，未登录访客可通过登录窗口自主注册新普通账号；关闭后仅系统管理员可在管理页创建用户
              </span>
            </div>
            <input
              type="checkbox"
              checked={settings.allowRegistration ?? true}
              onChange={(e) => setSettings({ ...settings, allowRegistration: e.target.checked })}
              className="h-4 w-4 rounded bg-slate-950 border-slate-700 text-indigo-600 focus:ring-0 cursor-pointer"
            />
          </div>
        </div>

        <div className="pt-4 flex items-center justify-end space-x-3">
          {saved && (
            <span className="text-xs text-emerald-400 font-medium flex items-center space-x-1">
              <CheckCircle2 className="h-4 w-4" />
              <span>配置保存成功！</span>
            </span>
          )}
          <button
            type="submit"
            disabled={saving}
            className={`flex items-center space-x-2 px-6 py-2.5 rounded-xl bg-indigo-600 hover:bg-indigo-500 text-xs font-semibold text-white transition shadow-lg shadow-indigo-600/20 ${
              saving ? 'opacity-70 cursor-not-allowed' : ''
            }`}
          >
            <Save className="h-4 w-4" />
            <span>{saving ? '保存中...' : '保存系统配置'}</span>
          </button>
        </div>
      </form>

      {/* Clear All Chunks Confirm Modal */}
      <ConfirmModal
        isOpen={showCleanConfirm}
        title="清空全部临时分片缓存"
        message="确定要清空全部临时分片吗？这将删除所有正在下载或已暂停任务的本地未完成分片缓存。已下载完成的文件不受影响。"
        confirmText="确认清空全部"
        type="warning"
        loading={cleaningTemp}
        onConfirm={() => executeCleanTemp(true)}
        onClose={() => setShowCleanConfirm(false)}
      />
    </div>
  );
};
