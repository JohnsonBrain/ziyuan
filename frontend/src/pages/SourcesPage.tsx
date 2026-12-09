import {
  getErrorMessage } from '../utils/error';
import React,
  { useEffect,
  useState,
  useMemo,
  useRef } from 'react';
import {
  Server,
  Zap,
  Search,
  Plus,
  X,
  CheckSquare,
  Square,
  Power,
  PowerOff,
  CheckCircle2,
  XCircle,
  ChevronLeft,
  ChevronRight,
  Download,
  Upload,
  Trash2,
  Loader2,
  ArrowUpDown,
  ArrowUp,
  ArrowDown,
} from 'lucide-react';
import { Source } from '../types';
import { api } from '../services/api';
import { useToast } from '../components/Toast';
import { ConfirmModal } from '../components/ConfirmModal';

type StatusFilter = 'all' | 'enabled' | 'disabled';
type SpeedFilter = 'all' | 'fast' | 'medium' | 'slow';
type SourceSortField = 'default' | 'latency' | 'resources' | 'name';
type SourceSortOrder = 'asc' | 'desc';

export const SourcesPage: React.FC = () => {
  const { success, error, info } = useToast();
  const [sources, setSources] = useState<Source[]>([]);
  const [filterText, setFilterText] = useState('');
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testingSingleId, setTestingSingleId] = useState<string | null>(null);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');
  const [speedFilter, setSpeedFilter] = useState<SpeedFilter>('all');
  const [sortField, setSortField] = useState<SourceSortField>(() => {
    try {
      return (localStorage.getItem('zy_sources_sort_field') as SourceSortField) || 'default';
    } catch {
      return 'default';
    }
  });
  const [sortOrder, setSortOrder] = useState<SourceSortOrder>(() => {
    try {
      return (localStorage.getItem('zy_sources_sort_order') as SourceSortOrder) || 'asc';
    } catch {
      return 'asc';
    }
  });

  const handleSortFieldChange = (field: SourceSortField) => {
    setSortField(field);
    try {
      localStorage.setItem('zy_sources_sort_field', field);
    } catch (_) {}
  };

  const handleSortOrderToggle = () => {
    const next = sortOrder === 'asc' ? 'desc' : 'asc';
    setSortOrder(next);
    try {
      localStorage.setItem('zy_sources_sort_order', next);
    } catch (_) {}
  };

  // Pagination
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(18);

  // Batch selection state
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [batchOperating, setBatchOperating] = useState(false);

  // Add Custom Source Modal
  const [showAddModal, setShowAddModal] = useState(false);
  const [newSource, setNewSource] = useState({ name: '', api: '', speed: 'fast' });
  const [addLoading, setAddLoading] = useState(false);

  // Delete Confirm Modal
  const [deleteConfirm, setDeleteConfirm] = useState<{
    type: 'single' | 'batch';
    id?: string;
    name?: string;
    count?: number;
  } | null>(null);
  const [deleteLoading, setDeleteLoading] = useState(false);

  const fetchSources = async () => {
    try {
      const data = await api.getSources(false);
      setSources(data);
      setLoadFailed(false);
    } catch (err) {
      // A failed load used to be console-only, so an expired session or a 500 looked
      // exactly like "there are no sources yet".
      setLoadFailed(true);
      error('加载采集源列表失败: ' + (getErrorMessage(err) || err));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchSources();
  }, []);

  useEffect(() => {
    if (!showAddModal) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        setShowAddModal(false);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [showAddModal]);

  const handleToggle = async (id: string, currentEnabled: boolean) => {
    try {
      await api.toggleSource(id, !currentEnabled);
      setSources((prev) =>
        prev.map((s) => (s.id === id ? { ...s, enabled: !currentEnabled } : s))
      );
      if (!currentEnabled) {
        success('已启用该站点');
      } else {
        info('已停用该站点');
      }
    } catch (err) {
      error(`切换采集源状态失败: ${getErrorMessage(err) || err}`);
    }
  };

  const offlineCount = useMemo(() => {
    return sources.filter((s) => s.lastCheckAt && s.latencyMs <= 0 && s.enabled).length;
  }, [sources]);

  const [slowLatencyThreshold, setSlowLatencyThreshold] = useState<number>(() => {
    try {
      const saved = localStorage.getItem('zy_slow_source_threshold');
      return saved ? parseInt(saved, 10) : 2000;
    } catch (_) {
      return 2000;
    }
  });

  const slowCount = useMemo(() => {
    return sources.filter((s) => s.lastCheckAt && s.latencyMs > slowLatencyThreshold && s.enabled).length;
  }, [sources, slowLatencyThreshold]);

  const handleDisableOffline = async () => {
    try {
      const res = await api.disableOfflineSources();
      if (res.disabledCount > 0) {
        success(`已成功停用 ${res.disabledCount} 个离线/超时采集站点！`);
      } else {
        info('当前没有探测超时的已启用站点');
      }
      fetchSources();
    } catch (err) {
      error(`批量停用离线源失败: ${getErrorMessage(err) || err}`);
    }
  };

  const handleDisableSlowSources = async () => {
    const slowIds = sources
      .filter((s) => s.lastCheckAt && s.latencyMs > slowLatencyThreshold && s.enabled)
      .map((s) => s.id);
    if (slowIds.length === 0) {
      info(`当前没有延迟超过 ${slowLatencyThreshold}ms 的已启用慢速站点`);
      return;
    }
    try {
      await api.batchToggleSources(slowIds, false);
      success(`已批量停用 ${slowIds.length} 个高延迟站点 (>${slowLatencyThreshold}ms)，全网聚合速度显著提升！`);
      fetchSources();
    } catch (err) {
      error(`停用高延迟源失败: ${getErrorMessage(err) || err}`);
    }
  };

  const handleDeleteSource = (id: string, name: string) => {
    setDeleteConfirm({ type: 'single', id, name });
  };

  const handleBatchDelete = () => {
    if (selectedIds.size === 0) return;
    setDeleteConfirm({ type: 'batch', count: selectedIds.size });
  };

  const executeDeleteConfirm = async () => {
    if (!deleteConfirm) return;
    setDeleteLoading(true);
    try {
      if (deleteConfirm.type === 'single' && deleteConfirm.id) {
        const deleteId = deleteConfirm.id;
        await api.deleteSource(deleteId);
        setSources((prev) => prev.filter((s) => s.id !== deleteId));
        setSelectedIds((prev) => {
          if (!prev.has(deleteId)) return prev;
          const next = new Set(prev);
          next.delete(deleteId);
          return next;
        });
        success(`已删除采集源「${deleteConfirm.name}」`);
      } else if (deleteConfirm.type === 'batch') {
        const ids = Array.from(selectedIds);
        const idSet = new Set(ids);
        await api.batchDeleteSources(ids);
        setSources((prev) => prev.filter((s) => !idSet.has(s.id)));
        setSelectedIds(new Set());
        success(`已成功批量删除 ${ids.length} 个采集源`);
      }
      setDeleteConfirm(null);
    } catch (err) {
      error(`删除失败: ${getErrorMessage(err) || err}`);
    } finally {
      setDeleteLoading(false);
    }
  };

  // Batch toggle selected sources
  const handleBatchToggle = async (enable: boolean) => {
    if (selectedIds.size === 0) return;
    const ids = Array.from(selectedIds);
    setBatchOperating(true);
    try {
      await api.batchToggleSources(ids, enable);
      setSources((prev) =>
        prev.map((s) => (selectedIds.has(s.id) ? { ...s, enabled: enable } : s))
      );
      success(`已成功批量${enable ? '启用' : '禁用'} ${ids.length} 个采集站点！`);
      setSelectedIds(new Set());
    } catch (err) {
      error(`批量操作失败: ${getErrorMessage(err) || err}`);
    } finally {
      setBatchOperating(false);
    }
  };

  // Selection toggles
  const toggleSelectOne = (id: string) => {
    const next = new Set(selectedIds);
    if (next.has(id)) {
      next.delete(id);
    } else {
      next.add(id);
    }
    setSelectedIds(next);
  };

  const handleSelectAllVisible = () => {
    const next = new Set(selectedIds);
    filteredSources.forEach((s) => next.add(s.id));
    setSelectedIds(next);
    info(`已选中当前筛选的 ${filteredSources.length} 个站点`);
  };

  const handleInvertSelectVisible = () => {
    const next = new Set<string>();
    filteredSources.forEach((s) => {
      if (!selectedIds.has(s.id)) {
        next.add(s.id);
      }
    });
    setSelectedIds(next);
  };

  const handleClearSelection = () => {
    setSelectedIds(new Set());
  };

  const handleTestAll = async () => {
    setTesting(true);
    info('已开始全量源并发测速探测...');
    try {
      const results = await api.testSources();
      let availableCount = 0;
      let timeoutCount = 0;
      let fastCount = 0;
      for (const lat of Object.values(results)) {
        if (lat > 0) {
          availableCount++;
          if (lat < 250) fastCount++;
        } else {
          timeoutCount++;
        }
      }
      setSources((prev) =>
        prev.map((s) => {
          if (results[s.id] !== undefined) {
            return {
              ...s,
              latencyMs: results[s.id],
              lastCheckAt: new Date().toISOString(),
            };
          }
          return s;
        })
      );
      success(`全网测速完成！${availableCount} 个源畅通可用 (${fastCount} 个极速响应)，${timeoutCount} 个超时`);
    } catch (err) {
      error(`测速失败: ${err}`);
    } finally {
      setTesting(false);
    }
  };

  const handlePingSingleSource = async (id: string) => {
    setTestingSingleId(id);
    try {
      const res = await api.testSource(id);
      setSources((prev) =>
        prev.map((s) => {
          if (s.id === id) {
            return {
              ...s,
              latencyMs: res.latencyMs,
              totalResources: res.totalResources > 0 ? res.totalResources : s.totalResources,
              lastCheckAt: new Date().toISOString(),
            };
          }
          return s;
        })
      );
      if (res.latencyMs > 0) {
        success(`测速完成: 响应延迟 ${res.latencyMs}ms`);
      } else {
        error('采集站点响应超时或无法连接');
      }
    } catch (err) {
      error(`单站测速失败: ${getErrorMessage(err) || err}`);
    } finally {
      setTestingSingleId(null);
    }
  };

  const handleAddSource = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newSource.name.trim() || !newSource.api.trim()) return;

    setAddLoading(true);
    try {
      await api.addSource({
        name: newSource.name.trim(),
        api: newSource.api.trim(),
        speed: newSource.speed,
        apiType: 'json',
      });
      setShowAddModal(false);
      setNewSource({ name: '', api: '', speed: 'fast' });
      fetchSources();
      success('自定义源添加并启用成功！');
    } catch (err) {
      error(`添加自定义源失败: ${err}`);
    } finally {
      setAddLoading(false);
    }
  };

  // Export sources JSON
  const handleExportSources = async () => {
    try {
      const data = await api.exportSources();
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `ziyuan-sources-${new Date().toISOString().slice(0, 10)}.json`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      // Slow browsers may not have started reading the blob yet at 1s.
      setTimeout(() => URL.revokeObjectURL(url), 60000);
      success(`成功导出 ${data.length} 个采集源配置 JSON 文件`);
    } catch (err) {
      error(`导出失败: ${getErrorMessage(err) || err}`);
    }
  };

  // Import sources JSON
  const handleImportFile = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;

    const reader = new FileReader();
    reader.onload = async (event) => {
      try {
        const text = event.target?.result as string;
        const parsed = JSON.parse(text);
        let list: Source[] = [];
        if (Array.isArray(parsed)) {
          list = parsed;
        } else if (parsed && Array.isArray(parsed.data)) {
          list = parsed.data;
        } else if (parsed && Array.isArray(parsed.list)) {
          list = parsed.list;
        } else {
          throw new Error('未识别到有效的采集源数组');
        }

        const res = await api.importSources(list);
        fetchSources();
        success(res.imported > 0 ? `成功导入/更新 ${res.imported} 个采集站点！` : '未发现可导入的有效源记录');
      } catch (err) {
        error(`解析导入文件失败: ${getErrorMessage(err) || err}`);
      } finally {
        if (e.target) e.target.value = '';
      }
    };
    reader.readAsText(file);
  };

  // Combined filters: Text search + Status filter (all/enabled/disabled) + Speed filter + Multi-dimensional sort
  const filteredSources = useMemo(() => {
    const list = sources.filter((s) => {
      const matchesText =
        s.name.toLowerCase().includes(filterText.toLowerCase()) ||
        s.api.toLowerCase().includes(filterText.toLowerCase());

      const matchesStatus =
        statusFilter === 'all'
          ? true
          : statusFilter === 'enabled'
          ? s.enabled
          : !s.enabled;

      const matchesSpeed = speedFilter === 'all' || s.speed === speedFilter;

      return matchesText && matchesStatus && matchesSpeed;
    });

    if (sortField === 'default') return list;

    return [...list].sort((a, b) => {
      let comparison = 0;
      switch (sortField) {
        case 'latency': {
          const latA = a.latencyMs > 0 ? a.latencyMs : 999999;
          const latB = b.latencyMs > 0 ? b.latencyMs : 999999;
          comparison = latA - latB;
          break;
        }
        case 'resources':
          comparison = (a.totalResources || 0) - (b.totalResources || 0);
          break;
        case 'name':
          comparison = a.name.localeCompare(b.name, 'zh-CN');
          break;
      }
      return sortOrder === 'asc' ? comparison : -comparison;
    });
  }, [sources, filterText, statusFilter, speedFilter, sortField, sortOrder]);

  // Pagination calculation
  const totalItems = filteredSources.length;
  const totalPages = Math.max(1, Math.ceil(totalItems / pageSize));
  const currentSafePage = Math.max(1, Math.min(currentPage, totalPages));

  // Reset to page 1 whenever filters or page size change
  const prevFilterRef = useRef({ filterText, statusFilter, speedFilter, pageSize });
  useEffect(() => {
    const prev = prevFilterRef.current;
    if (
      prev.filterText !== filterText ||
      prev.statusFilter !== statusFilter ||
      prev.speedFilter !== speedFilter ||
      prev.pageSize !== pageSize
    ) {
      prevFilterRef.current = { filterText, statusFilter, speedFilter, pageSize };
      setCurrentPage(1);
    }
  }, [filterText, statusFilter, speedFilter, pageSize]);

  useEffect(() => {
    if (currentPage > totalPages) {
      setCurrentPage(totalPages);
    } else if (currentPage < 1) {
      setCurrentPage(1);
    }
  }, [currentPage, totalPages]);

  const paginatedSources = useMemo(() => {
    const start = (currentSafePage - 1) * pageSize;
    return filteredSources.slice(start, start + pageSize);
  }, [filteredSources, currentSafePage, pageSize]);

  const getLatencyBadge = (source: Source) => {
    const latency = source.latencyMs;
    if (!source.lastCheckAt) {
      return (
        <span className="text-[11px] px-2 py-0.5 rounded-full bg-slate-800 text-slate-500 font-mono">
          未测速
        </span>
      );
    }
    if (latency <= 0) {
      return (
        <span className="text-[11px] px-2 py-0.5 rounded-full bg-rose-500/15 text-rose-400 font-mono font-semibold border border-rose-500/40">
          离线 / 超时
        </span>
      );
    }
    if (latency < 250) {
      return (
        <span className="inline-flex items-center space-x-1 text-[11px] px-2 py-0.5 rounded-full bg-emerald-500/15 text-emerald-300 font-mono font-bold border border-emerald-400/50 shadow-xs shadow-emerald-500/20">
          <Zap className="h-3 w-3 fill-emerald-400 text-emerald-400" />
          <span>{latency} ms</span>
        </span>
      );
    }
    if (latency < 600) {
      return (
        <span className="text-[11px] px-2 py-0.5 rounded-full bg-emerald-500/10 text-emerald-400 font-mono font-semibold border border-emerald-500/30">
          {latency} ms
        </span>
      );
    }
    if (latency < 1500) {
      return (
        <span className="text-[11px] px-2 py-0.5 rounded-full bg-amber-500/10 text-amber-400 font-mono font-semibold border border-amber-500/30">
          {latency} ms
        </span>
      );
    }
    return (
      <span className="text-[11px] px-2 py-0.5 rounded-full bg-rose-500/10 text-rose-400 font-mono font-semibold border border-rose-500/30">
        高延时 ({latency} ms)
      </span>
    );
  };

  const enabledCount = sources.filter((s) => s.enabled).length;
  const disabledCount = sources.length - enabledCount;

  return (
    <div className="space-y-6">
      {/* Top Banner */}
      <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between pb-4 border-b border-slate-800 gap-4">
        <div>
          <h2 className="text-xl font-bold text-white flex items-center space-x-2">
            <Server className="h-6 w-6 text-indigo-400" />
            <span>CMS 采集源站点管理</span>
          </h2>
          <p className="text-xs text-slate-400 mt-1">
            收录 <strong>{sources.length}</strong> 个标准接口 · 已启用 <strong className="text-emerald-400">{enabledCount}</strong> 个 · 已禁用 <strong className="text-slate-400">{disabledCount}</strong> 个
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <label className="flex items-center space-x-1.5 px-3 py-2 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs font-semibold text-slate-300 hover:text-white transition active:scale-95 cursor-pointer border border-slate-700/60 shadow-sm">
            <Upload className="h-3.5 w-3.5" />
            <span>导入源规则</span>
            <input
              type="file"
              accept=".json"
              onChange={handleImportFile}
              className="hidden"
            />
          </label>

          <button
            onClick={handleExportSources}
            className="flex items-center space-x-1.5 px-3 py-2 rounded-xl bg-slate-800 hover:bg-slate-700 text-xs font-semibold text-slate-300 hover:text-white transition active:scale-95 cursor-pointer border border-slate-700/60 shadow-sm"
            title="导出全部采集源配置为 JSON 文件进行本地备份"
          >
            <Download className="h-3.5 w-3.5" />
            <span>导出配置 JSON</span>
          </button>

          <button
            onClick={handleTestAll}
            disabled={testing}
            className={`flex items-center space-x-1.5 px-3.5 py-2 rounded-xl text-xs font-semibold text-white transition active:scale-95 cursor-pointer ${
              testing
                ? 'bg-amber-600/50 cursor-not-allowed opacity-60'
                : 'bg-amber-600 hover:bg-amber-500 shadow-md shadow-amber-600/20'
            }`}
          >
            <Zap className={`h-4 w-4 ${testing ? 'animate-bounce' : ''}`} />
            <span>{testing ? '全量测速中...' : '全量源测速'}</span>
          </button>

          {offlineCount > 0 && (
            <button
              onClick={handleDisableOffline}
              className="flex items-center space-x-1.5 px-3.5 py-2 rounded-xl bg-rose-500/20 hover:bg-rose-500 text-rose-300 hover:text-white text-xs font-semibold border border-rose-500/40 transition active:scale-95 shadow-sm cursor-pointer"
              title="一键将所有探测超时/失效的采集站点批量停用"
            >
              <PowerOff className="h-3.5 w-3.5" />
              <span>停用离线源 ({offlineCount})</span>
            </button>
          )}

          {slowCount > 0 && (
            <div className="flex items-center rounded-xl bg-amber-500/15 border border-amber-500/30 overflow-hidden shadow-sm">
              <button
                type="button"
                onClick={handleDisableSlowSources}
                className="flex items-center space-x-1.5 px-3 py-2 text-amber-300 hover:bg-amber-500 hover:text-white text-xs font-semibold transition active:scale-95 cursor-pointer"
                title={`一键停用所有响应延迟超过 ${slowLatencyThreshold}ms 的慢速采集源`}
              >
                <PowerOff className="h-3.5 w-3.5" />
                <span>停用慢速源 ({slowCount})</span>
              </button>
              <select
                value={slowLatencyThreshold}
                onChange={(e) => {
                  const val = parseInt(e.target.value, 10);
                  setSlowLatencyThreshold(val);
                  try {
                    localStorage.setItem('zy_slow_source_threshold', String(val));
                  } catch (_) {}
                }}
                className="bg-transparent text-amber-400 text-xs py-2 pr-2.5 pl-1 font-mono focus:outline-none border-l border-amber-500/20 cursor-pointer"
                title="选择判定高延迟的阈值"
              >
                <option value={1500} className="bg-slate-900 text-slate-200">&gt;1500ms</option>
                <option value={2000} className="bg-slate-900 text-slate-200">&gt;2000ms</option>
                <option value={3000} className="bg-slate-900 text-slate-200">&gt;3000ms</option>
                <option value={5000} className="bg-slate-900 text-slate-200">&gt;5000ms</option>
              </select>
            </div>
          )}

          <button
            onClick={() => setShowAddModal(true)}
            className="flex items-center space-x-1.5 px-3.5 py-2 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-xs font-semibold text-white transition active:scale-95 shadow-md shadow-indigo-600/20 cursor-pointer"
          >
            <Plus className="h-4 w-4" />
            <span>添加自定义源</span>
          </button>
        </div>
      </div>

      {/* Filter and Status Toolbar */}
      <div className="bg-slate-900 border border-slate-800 p-4 rounded-2xl space-y-3.5">
        <div className="flex flex-col lg:flex-row items-stretch lg:items-center justify-between gap-3">
          {/* Status Filter Tabs (All / Enabled / Disabled) */}
          <div className="flex items-center space-x-1.5 bg-slate-950 p-1 rounded-xl border border-slate-800 text-xs">
            <button
              onClick={() => setStatusFilter('all')}
              className={`flex items-center space-x-1.5 px-3 py-1.5 rounded-lg font-medium transition ${
                statusFilter === 'all'
                  ? 'bg-indigo-600 text-white shadow-sm'
                  : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              <span>全部状态</span>
              <span className="px-1.5 py-0.2 rounded-full bg-slate-800 text-[10px] text-slate-300">
                {sources.length}
              </span>
            </button>

            <button
              onClick={() => setStatusFilter('enabled')}
              className={`flex items-center space-x-1.5 px-3 py-1.5 rounded-lg font-medium transition ${
                statusFilter === 'enabled'
                  ? 'bg-emerald-600 text-white shadow-sm'
                  : 'text-slate-400 hover:text-emerald-400'
              }`}
            >
              <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />
              <span>已启用</span>
              <span className="px-1.5 py-0.2 rounded-full bg-emerald-950 text-[10px] text-emerald-300 border border-emerald-800/50">
                {enabledCount}
              </span>
            </button>

            <button
              onClick={() => setStatusFilter('disabled')}
              className={`flex items-center space-x-1.5 px-3 py-1.5 rounded-lg font-medium transition ${
                statusFilter === 'disabled'
                  ? 'bg-rose-600 text-white shadow-sm'
                  : 'text-slate-400 hover:text-rose-400'
              }`}
            >
              <XCircle className="h-3.5 w-3.5 text-rose-400" />
              <span>已禁用</span>
              <span className="px-1.5 py-0.2 rounded-full bg-rose-950 text-[10px] text-rose-300 border border-rose-800/50">
                {disabledCount}
              </span>
            </button>
          </div>

          {/* Search Input & Speed Filters */}
          <div className="flex flex-col sm:flex-row items-stretch sm:items-center gap-2.5">
            <div className="relative w-full sm:w-64">
              <Search className="absolute left-3 top-2.5 h-4 w-4 text-slate-400" />
              <input
                type="text"
                value={filterText}
                onChange={(e) => {
                  setFilterText(e.target.value);
                  setCurrentPage(1);
                }}
                placeholder="搜索源站名称或域名..."
                className="w-full bg-slate-950 border border-slate-700/80 rounded-xl pl-9 pr-7 py-1.5 text-xs text-slate-200 placeholder-slate-500 focus:outline-none focus:border-indigo-500"
              />
              {filterText && (
                <button
                  type="button"
                  onClick={() => {
                    setFilterText('');
                    setCurrentPage(1);
                  }}
                  className="absolute right-2.5 top-2 p-0.5 text-slate-400 hover:text-white rounded transition"
                  title="清空搜索"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>

            {/* Speed Pills */}
            <div className="flex items-center space-x-1 text-xs">
              {(['all', 'fast', 'medium', 'slow'] as const).map((spd) => (
                <button
                  key={spd}
                  onClick={() => {
                    setSpeedFilter(spd);
                    setCurrentPage(1);
                  }}
                  className={`px-2.5 py-1.5 rounded-lg font-medium transition ${
                    speedFilter === spd
                      ? 'bg-slate-700 text-white border border-slate-600'
                      : 'bg-slate-950 text-slate-400 hover:text-slate-200 border border-slate-800'
                  }`}
                >
                  {spd === 'all'
                    ? '全部速度'
                    : spd === 'fast'
                    ? '🚀 极速'
                    : spd === 'medium'
                    ? '⚡ 标准'
                    : '较慢'}
                </button>
              ))}
            </div>

            {/* Sort Controls */}
            <div className="flex items-center space-x-1 bg-slate-950 border border-slate-700/80 rounded-xl px-2.5 py-1 text-xs">
              <ArrowUpDown className="h-3.5 w-3.5 text-slate-400 shrink-0" />
              <select
                value={sortField}
                onChange={(e) => handleSortFieldChange(e.target.value as SourceSortField)}
                className="bg-transparent text-slate-200 text-xs focus:outline-none cursor-pointer pr-1"
                title="选择排序方式"
              >
                <option value="default" className="bg-slate-900 text-slate-200">默认排序</option>
                <option value="latency" className="bg-slate-900 text-slate-200">响应延迟</option>
                <option value="resources" className="bg-slate-900 text-slate-200">资源数量</option>
                <option value="name" className="bg-slate-900 text-slate-200">源名称</option>
              </select>
              {sortField !== 'default' && (
                <button
                  type="button"
                  onClick={handleSortOrderToggle}
                  className="p-1 rounded hover:bg-slate-800 text-indigo-400 transition cursor-pointer"
                  title={sortOrder === 'asc' ? '当前正序（点击切换为倒序）' : '当前倒序（点击切换为正序）'}
                >
                  {sortOrder === 'asc' ? <ArrowUp className="h-3.5 w-3.5" /> : <ArrowDown className="h-3.5 w-3.5" />}
                </button>
              )}
            </div>
          </div>
        </div>

        {/* Batch Operation Bar */}
        <div className="flex flex-col sm:flex-row items-start sm:items-center justify-between pt-3 border-t border-slate-800/80 gap-3 text-xs">
          <div className="flex flex-wrap items-center gap-3">
            <span className="text-slate-400">
              共 <strong className="text-white">{filteredSources.length}</strong> 个源 · 第{' '}
              <strong className="text-indigo-400">{currentSafePage}</strong> / {totalPages} 页 · 已勾选{' '}
              <strong className="text-indigo-400 font-bold">{selectedIds.size}</strong> 个
            </span>
            <div className="flex items-center space-x-1.5">
              <button
                onClick={handleSelectAllVisible}
                className="px-2.5 py-1 rounded-md bg-slate-800 hover:bg-slate-700 text-slate-300 transition"
              >
                全选可见
              </button>
              <button
                onClick={handleInvertSelectVisible}
                className="px-2.5 py-1 rounded-md bg-slate-800 hover:bg-slate-700 text-slate-300 transition"
              >
                反选
              </button>
              {selectedIds.size > 0 && (
                <button
                  onClick={handleClearSelection}
                  className="px-2.5 py-1 rounded-md bg-slate-800 hover:bg-slate-700 text-slate-400 transition"
                >
                  清空
                </button>
              )}
            </div>
          </div>

          {/* Batch Action Buttons & Page size */}
          <div className="flex items-center space-x-2.5 w-full sm:w-auto justify-end">
            <select
              value={pageSize}
              onChange={(e) => {
                setPageSize(Number(e.target.value));
                setCurrentPage(1);
              }}
              className="bg-slate-950 border border-slate-800 rounded-lg px-2 py-1 text-slate-300 text-xs focus:outline-none cursor-pointer"
            >
              {[18, 36, 72].map((sz) => (
                <option key={sz} value={sz}>
                  {sz}条/页
                </option>
              ))}
            </select>

            <button
              disabled={selectedIds.size === 0 || batchOperating}
              onClick={() => handleBatchToggle(true)}
              className={`flex items-center space-x-1.5 px-3.5 py-1.5 rounded-xl text-xs font-semibold text-white transition active:scale-95 ${
                selectedIds.size === 0 || batchOperating
                  ? 'bg-emerald-600/30 text-emerald-300/40 cursor-not-allowed border border-emerald-500/10'
                  : 'bg-emerald-600 hover:bg-emerald-500 shadow-md shadow-emerald-600/20 cursor-pointer'
              }`}
            >
              <Power className="h-3.5 w-3.5" />
              <span>批量启用 ({selectedIds.size})</span>
            </button>

            <button
              disabled={selectedIds.size === 0 || batchOperating}
              onClick={() => handleBatchToggle(false)}
              className={`flex items-center space-x-1.5 px-3.5 py-1.5 rounded-xl text-xs font-semibold text-white transition active:scale-95 ${
                selectedIds.size === 0 || batchOperating
                  ? 'bg-rose-600/30 text-rose-300/40 cursor-not-allowed border border-rose-500/10'
                  : 'bg-rose-600 hover:bg-rose-500 shadow-md shadow-rose-600/20 cursor-pointer'
              }`}
            >
              <PowerOff className="h-3.5 w-3.5" />
              <span>批量禁用 ({selectedIds.size})</span>
            </button>

            <button
              disabled={selectedIds.size === 0 || batchOperating}
              onClick={handleBatchDelete}
              className={`flex items-center space-x-1.5 px-3.5 py-1.5 rounded-xl text-xs font-semibold text-white transition active:scale-95 ${
                selectedIds.size === 0 || batchOperating
                  ? 'bg-rose-950/40 text-rose-500/40 cursor-not-allowed border border-rose-900/20'
                  : 'bg-rose-900/60 hover:bg-rose-700 text-rose-200 hover:text-white border border-rose-500/30 cursor-pointer'
              }`}
              title="彻底删除选中的采集源"
            >
              <Trash2 className="h-3.5 w-3.5" />
              <span>批量删除 ({selectedIds.size})</span>
            </button>
          </div>
        </div>
      </div>

      {/* Source Cards Grid */}
      {loading ? (
        <div className="py-20 text-center text-sm text-slate-500">加载采集源站点中...</div>
      ) : loadFailed ? (
        <div className="py-20 text-center space-y-3 bg-slate-900/40 border border-slate-800/60 rounded-3xl">
          <Server className="h-10 w-10 text-slate-700 mx-auto" />
          <h4 className="text-sm font-medium text-slate-300">采集源列表加载失败</h4>
          <p className="text-xs text-slate-500">可能是网络中断或登录状态失效，请重试</p>
          <button
            onClick={() => {
              setLoading(true);
              void fetchSources();
            }}
            className="px-4 py-2 text-xs font-medium text-white bg-indigo-600 hover:bg-indigo-500 rounded-xl transition"
          >
            重新加载
          </button>
        </div>
      ) : paginatedSources.length === 0 ? (
        <div className="py-20 text-center space-y-2 bg-slate-900/40 border border-slate-800/60 rounded-3xl">
          <Server className="h-10 w-10 text-slate-700 mx-auto" />
          <h4 className="text-sm font-medium text-slate-300">未找到符合筛选条件的采集站点</h4>
          <p className="text-xs text-slate-500">请尝试调整搜索关键词或状态过滤器</p>
        </div>
      ) : (
        <div className="space-y-6">
          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3.5">
            {paginatedSources.map((source) => {
            const isSelected = selectedIds.has(source.id);
            return (
              <div
                key={source.id}
                className={`group relative bg-slate-900 border rounded-2xl p-4 transition space-y-3 cursor-pointer select-none ${
                  isSelected
                    ? 'border-indigo-500 bg-indigo-950/20 shadow-lg shadow-indigo-500/10'
                    : source.enabled
                    ? 'border-slate-800 hover:border-slate-700'
                    : 'border-slate-800/40 opacity-60 bg-slate-950/40'
                }`}
                onClick={() => toggleSelectOne(source.id)}
              >
                {/* Header with Checkbox */}
                <div className="flex items-center justify-between">
                  <div className="flex items-center space-x-2.5 truncate">
                    {/* Checkbox */}
                    <div
                      className="shrink-0 p-0.5 text-indigo-400"
                      onClick={(e) => {
                        e.stopPropagation();
                        toggleSelectOne(source.id);
                      }}
                    >
                      {isSelected ? (
                        <CheckSquare className="h-4 w-4 text-indigo-400" />
                      ) : (
                        <Square className="h-4 w-4 text-slate-600 group-hover:text-slate-400 transition" />
                      )}
                    </div>

                    <div
                      className={`h-2 w-2 rounded-full shrink-0 ${
                        source.enabled ? 'bg-emerald-400' : 'bg-slate-600'
                      }`}
                    />
                    <span className="font-bold text-sm text-white truncate">{source.name}</span>
                  </div>

                  <div className="flex items-center space-x-2 shrink-0">
                    {getLatencyBadge(source)}
                    {/* Ping Single Source Button */}
                    <button
                      onClick={(e) => {
                        e.stopPropagation();
                        handlePingSingleSource(source.id);
                      }}
                      disabled={testingSingleId === source.id}
                      className="p-1 rounded-md text-slate-400 hover:text-amber-300 hover:bg-slate-800 transition cursor-pointer"
                      title="单站即时测速探活"
                    >
                      {testingSingleId === source.id ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin text-amber-400" />
                      ) : (
                        <Zap className="h-3.5 w-3.5" />
                      )}
                    </button>
                    {/* Toggle Button */}
                    <button
                      onClick={(e) => {
                        e.stopPropagation();
                        handleToggle(source.id, source.enabled);
                      }}
                      className={`text-xs px-2 py-0.5 rounded-md font-medium transition cursor-pointer ${
                        source.enabled
                          ? 'bg-slate-800 text-slate-300 hover:bg-rose-500/20 hover:text-rose-300 hover:border-rose-500/30'
                          : 'bg-emerald-600/20 border border-emerald-500/30 text-emerald-300 hover:bg-emerald-600 hover:text-white'
                      }`}
                    >
                      {source.enabled ? '禁用' : '启用'}
                    </button>
                    {/* Delete Single Source Button */}
                    <button
                      onClick={(e) => {
                        e.stopPropagation();
                        handleDeleteSource(source.id, source.name);
                      }}
                      className="p-1 rounded-md text-slate-500 hover:text-rose-400 hover:bg-slate-800 transition cursor-pointer"
                      title="删除此采集源"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>

                {/* Endpoint Link */}
                <div className="text-[11px] text-slate-500 font-mono truncate" title={source.api}>
                  {source.api}
                </div>

                {/* Meta Stats */}
                <div className="flex items-center justify-between text-xs text-slate-400 pt-2 border-t border-slate-800/60">
                  <span>标称: {source.speed}</span>
                  <span>可用率: {source.uptime || '100%'}</span>
                  {source.totalResources > 0 && (
                    <span>资源量: {source.totalResources.toLocaleString()}</span>
                  )}
                </div>
              </div>
            );
          })}
        </div>

        {/* Pagination Controls */}
        {totalPages > 1 && (
          <div className="flex items-center justify-center space-x-2 pt-2">
            <button
              disabled={currentSafePage <= 1}
              onClick={() => {
                setCurrentPage((p) => Math.max(1, Math.min(p, totalPages) - 1));
                window.scrollTo({ top: 0, behavior: 'smooth' });
              }}
              className={`flex items-center space-x-1 px-3 py-1.5 rounded-xl border text-xs font-medium transition ${
                currentSafePage <= 1
                  ? 'bg-slate-900 border-slate-800 text-slate-600 cursor-not-allowed'
                  : 'bg-slate-900 border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white'
              }`}
            >
              <ChevronLeft className="h-3.5 w-3.5" />
              <span>上一页</span>
            </button>

            <div className="flex items-center space-x-1">
              {(() => {
                const pageWindowStart = Math.max(1, Math.min(currentSafePage - 2, totalPages - 4));
                return Array.from({ length: Math.min(5, totalPages) }).map((_, i) => {
                  const p = pageWindowStart + i;
                  const isActive = p === currentSafePage;
                  return (
                    <button
                      key={p}
                      onClick={() => {
                        setCurrentPage(p);
                        window.scrollTo({ top: 0, behavior: 'smooth' });
                      }}
                      className={`h-8 w-8 rounded-xl text-xs font-medium transition ${
                        isActive
                          ? 'bg-indigo-600 text-white font-bold shadow-md shadow-indigo-600/30'
                          : 'bg-slate-900 border border-slate-800 text-slate-400 hover:bg-slate-800 hover:text-white'
                      }`}
                    >
                      {p}
                    </button>
                  );
                });
              })()}
            </div>

            <button
              disabled={currentSafePage >= totalPages}
              onClick={() => {
                setCurrentPage((p) => Math.min(totalPages, Math.max(1, p) + 1));
                window.scrollTo({ top: 0, behavior: 'smooth' });
              }}
              className={`flex items-center space-x-1 px-3 py-1.5 rounded-xl border text-xs font-medium transition ${
                currentSafePage >= totalPages
                  ? 'bg-slate-900 border-slate-800 text-slate-600 cursor-not-allowed'
                  : 'bg-slate-900 border-slate-800 text-slate-300 hover:bg-slate-800 hover:text-white'
              }`}
            >
              <span>下一页</span>
              <ChevronRight className="h-3.5 w-3.5" />
            </button>
          </div>
        )}
      </div>
      )}

      {/* Add Custom Source Modal */}
      {showAddModal && (
        <div
          onClick={(e) => {
            if (e.target === e.currentTarget && !addLoading) setShowAddModal(false);
          }}
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 backdrop-blur-md p-4 animate-in fade-in duration-200"
        >
          <div className="w-full max-w-md bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] p-6 space-y-4 scale-100 animate-in zoom-in-95 duration-200">
            <div className="flex items-center justify-between pb-3 border-b border-slate-800/80">
              <div className="flex items-center space-x-2.5">
                <div className="p-1.5 rounded-xl bg-indigo-500/15 border border-indigo-500/30 text-indigo-400 shadow-sm shadow-indigo-500/20">
                  <Plus className="h-4 w-4" />
                </div>
                <h3 className="font-bold text-base text-white tracking-wide">添加自定义 MacCMS 接口</h3>
              </div>
              <button
                onClick={() => setShowAddModal(false)}
                disabled={addLoading}
                className="p-1.5 rounded-xl text-slate-400 hover:text-white hover:bg-slate-800/80 transition active:scale-95 cursor-pointer disabled:opacity-50"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <form onSubmit={handleAddSource} className="space-y-3.5">
              <div>
                <label className="text-xs font-medium text-slate-300 block mb-1.5">
                  站点名称
                </label>
                <input
                  type="text"
                  required
                  placeholder="例如: 我的专属影视站"
                  value={newSource.name}
                  onChange={(e) => setNewSource({ ...newSource, name: e.target.value })}
                  className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-100 focus:outline-none focus:border-indigo-500 focus:ring-1 focus:ring-indigo-500 transition"
                />
              </div>

              <div>
                <label className="text-xs font-medium text-slate-300 block mb-1.5">
                  MacCMS V10 API 接口地址
                </label>
                <input
                  type="url"
                  required
                  placeholder="https://example.com/api.php/provide/vod/"
                  value={newSource.api}
                  onChange={(e) => setNewSource({ ...newSource, api: e.target.value })}
                  className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-100 focus:outline-none focus:border-indigo-500 focus:ring-1 focus:ring-indigo-500 font-mono transition"
                />
              </div>

              <div>
                <label className="text-xs font-medium text-slate-300 block mb-1.5">
                  标称速度等级
                </label>
                <select
                  value={newSource.speed}
                  onChange={(e) => setNewSource({ ...newSource, speed: e.target.value })}
                  className="w-full bg-slate-950 border border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-100 focus:outline-none focus:border-indigo-500 cursor-pointer transition"
                >
                  <option value="fast">Fast (极速)</option>
                  <option value="medium">Medium (标准)</option>
                  <option value="slow">Slow (较慢)</option>
                </select>
              </div>

              <div className="pt-2 flex justify-end space-x-3 border-t border-slate-800/80">
                <button
                  type="button"
                  onClick={() => setShowAddModal(false)}
                  disabled={addLoading}
                  className="px-4 py-2 rounded-xl bg-slate-800/90 text-xs font-medium text-slate-300 hover:text-white hover:bg-slate-700/80 border border-slate-700/60 transition active:scale-95 cursor-pointer disabled:opacity-50"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={addLoading}
                  className="px-5 py-2 rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 hover:from-indigo-500 hover:to-violet-500 text-xs font-semibold text-white transition active:scale-95 shadow-lg shadow-indigo-600/30 hover:shadow-indigo-600/40 border border-indigo-500/30 flex items-center space-x-1.5 cursor-pointer disabled:opacity-50"
                >
                  {addLoading && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  <span>{addLoading ? '正在保存...' : '添加并启用'}</span>
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Delete Source Confirm Modal */}
      <ConfirmModal
        isOpen={deleteConfirm !== null}
        title={deleteConfirm?.type === 'batch' ? '批量删除采集源确认' : '删除采集源确认'}
        message={
          deleteConfirm?.type === 'batch'
            ? `确定要彻底删除选中的 ${deleteConfirm.count} 个采集站点吗？此操作无法撤销。`
            : `确定要彻底删除采集源「${deleteConfirm?.name}」吗？此操作无法撤销。`
        }
        confirmText={deleteConfirm?.type === 'batch' ? `确认删除 (${deleteConfirm.count})` : '确认删除'}
        type="danger"
        loading={deleteLoading}
        onConfirm={executeDeleteConfirm}
        onClose={() => setDeleteConfirm(null)}
      />
    </div>
  );
};
