// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { DownloadTask, VideoDetail } from '../types';
import { DownloadsPage } from './DownloadsPage';

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock('../services/api', () => ({
  api: {
    getCompletedPlaylist: vi.fn(), getDownloadTasks: vi.fn(), getDownloadTasksPaged: vi.fn(), getDiskSpace: vi.fn(), updateSettings: vi.fn(),
    getMediaToken: vi.fn(), subscribeDownloadEvents: vi.fn(() => vi.fn()), batchActionTasks: vi.fn(),
  },
}));
vi.mock('../components/VideoPlayerModal', () => ({
  default: ({ detail }: { detail: VideoDetail }) => (
    <div data-testid="playlist">{detail.playlists[0].episodes.map(ep => ep.name).join(',')}</div>
  ),
}));
vi.mock('../context/AuthContext', () => {
  const user = { id: 'alice' };
  return { useAuth: () => ({ user, isAdmin: true }) };
});
vi.mock('../components/Toast', () => ({ useToast: () => toast }));

const task: DownloadTask = {
  id: 'first', title: '测试剧', episode: '01', sourceName: 'source', sourceUrl: '',
  filePath: 'movie.mp4', tempDir: '', status: 'downloading', progress: 20,
  downloadedSegments: 1, totalSegments: 5, totalBytes: 1024, speedBytesSec: 0,
  errorMsg: '', createdAt: '2026-01-01', updatedAt: '2026-01-01',
};

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  localStorage.setItem('zy_downloads_view_mode', 'flat');
  vi.mocked(api.getDownloadTasks).mockResolvedValue([task]);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  localStorage.clear();
});

it('uses one task and disk request across local tabs and search', async () => {
  vi.useFakeTimers();
  await act(async () => { render(<DownloadsPage />); });
  fireEvent.click(screen.getByText('下载中 (1)'));
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '未命中' } });
  await act(async () => vi.advanceTimersByTime(300));
  expect(screen.queryByText(task.title)).toBeNull();
  expect(api.getDownloadTasks).toHaveBeenCalledTimes(1);
  expect(api.getDiskSpace).toHaveBeenCalledTimes(1);
});

it('patches only the speed limit and ignores an older disk response', async () => {
  let resolveDisk!: (data: Awaited<ReturnType<typeof api.getDiskSpace>>) => void;
  vi.mocked(api.getDiskSpace).mockReturnValueOnce(new Promise(resolve => { resolveDisk = resolve; }));
  vi.mocked(api.updateSettings).mockResolvedValueOnce({
    downloadDir: './downloads', maxConcurrentTasks: 3, maxThreadsPerTask: 8,
    enableFFmpeg: true, ffmpegPath: 'ffmpeg', maxDownloadSpeedMB: 10000,
  });
  await act(async () => { render(<DownloadsPage />); });
  fireEvent.click(screen.getByText('设置限速'));
  fireEvent.change(screen.getByPlaceholderText('0 代表不限制'), { target: { value: '12000' } });
  await act(async () => { fireEvent.click(screen.getByText('立即应用')); });
  expect(api.updateSettings).toHaveBeenCalledWith({ maxDownloadSpeedMB: 12000 });
  await act(async () => resolveDisk({ maxDownloadSpeedMB: 1, diskSpace: {
    totalBytes: 200, freeBytes: 100, availableBytes: 100, usedBytes: 100,
    usagePercent: 50, totalFormat: '200 B', availableFormat: '100 B',
  } }));
  expect(screen.getByText('限速: 10000 MB/s')).toBeTruthy();
});

it('retains a completion event that arrives before a stale list response', async () => {
  let finish!: (tasks: DownloadTask[]) => void;
  vi.mocked(api.getDownloadTasks).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  render(<DownloadsPage />);
  const receive = vi.mocked(api.subscribeDownloadEvents).mock.calls[0][0];
  act(() => receive({ taskId: task.id, title: task.title, episode: task.episode, status: 'completed', progress: 100 }));
  await act(async () => finish([task]));
  expect(screen.getByText('已完成 (1)')).toBeTruthy();
  expect(screen.getByText('播放')).toBeTruthy();
});

it('stops batch deletion if the selection can no longer be verified', async () => {
  await act(async () => { render(<DownloadsPage />); });
  fireEvent.click(screen.getByTitle('勾选任务'));
  vi.mocked(api.getDownloadTasks).mockRejectedValueOnce(new Error('offline'));
  await act(async () => { fireEvent.click(screen.getByText('批量删除')); });
  expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('无法核对'));
  expect(screen.queryByText('删除下载任务')).toBeNull();
  expect(api.batchActionTasks).not.toHaveBeenCalled();
});

it('fetches the corrected server page only once after the list shrinks', async () => {
  const result = { tasks: [{ ...task, status: 'completed' as const }], total: 11, page: 1, limit: 10 };
  vi.mocked(api.getDownloadTasksPaged)
    .mockResolvedValueOnce(result)
    .mockResolvedValueOnce({ ...result, tasks: [], page: 2, total: 1 })
    .mockResolvedValueOnce({ ...result, total: 1 });
  await act(async () => { render(<DownloadsPage />); });
  await act(async () => { fireEvent.click(screen.getByText('已完成 (0)')); });
  await act(async () => { fireEvent.click(screen.getByText('下一页')); });
  expect(vi.mocked(api.getDownloadTasksPaged).mock.calls.map(([options]) => options?.page)).toEqual([1, 2, 1]);
});

it('groups the complete series before pagination and skips the flat page request', async () => {
  localStorage.setItem('zy_downloads_view_mode', 'grouped');
  const series = Array.from({ length: 12 }, (_, i) => ({
    ...task, id: String(i), episode: String(i + 1), status: 'completed' as const, progress: 100,
  }));
  vi.mocked(api.getDownloadTasks).mockResolvedValueOnce(series);
  await act(async () => { render(<DownloadsPage />); });
  fireEvent.click(screen.getByText('已完成 (12)'));
  expect(screen.getByText('共 12 集')).toBeTruthy();
  expect(screen.queryByText('下一页')).toBeNull();
  expect(api.getDownloadTasksPaged).not.toHaveBeenCalled();
  expect(api.getDownloadTasks).toHaveBeenCalledTimes(1);
});

it('requests global numeric ordering and returns to page one on a sort change', async () => {
  const result = { tasks: [{ ...task, status: 'completed' as const }], total: 11, page: 1, limit: 10 };
  vi.mocked(api.getDownloadTasksPaged).mockResolvedValue(result);
  await act(async () => { render(<DownloadsPage />); });
  await act(async () => { fireEvent.click(screen.getByText('已完成 (0)')); });
  await act(async () => { fireEvent.click(screen.getByText('下一页')); });
  await act(async () => {
    fireEvent.change(screen.getByTitle('选择排序维度'), { target: { value: 'size' } });
  });
  await act(async () => { fireEvent.click(screen.getByTitle(/当前：倒序/)); });
  expect(vi.mocked(api.getDownloadTasksPaged).mock.calls.map(([q]) => [q?.page, q?.sortBy, q?.order]))
    .toEqual([[1, 'createdAt', 'desc'], [2, 'createdAt', 'desc'], [1, 'size', 'desc'], [1, 'size', 'asc']]);
});

it('offers retry instead of showing an empty list when loading fails', async () => {
  vi.mocked(api.getDownloadTasks).mockRejectedValueOnce(new Error('offline'));
  await act(async () => { render(<DownloadsPage />); });
  expect(screen.queryByText('当前分类暂无下载任务')).toBeNull();
  await act(async () => { fireEvent.click(screen.getByText('重新加载')); });
  expect(screen.getByText(task.title)).toBeTruthy();
  expect(screen.queryByRole('alert')).toBeNull();
});

it('does not report success for a partial backup or selection', async () => {
  await act(async () => { render(<DownloadsPage />); });
  vi.mocked(api.getDownloadTasks).mockRejectedValueOnce(new Error('offline'));
  await act(async () => { fireEvent.click(screen.getByText('导出清单')); });
  expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('已取消导出'));
  fireEvent.click(screen.getByTitle('勾选任务'));
  vi.mocked(api.getDownloadTasks).mockResolvedValueOnce([]);
  await act(async () => { fireEvent.click(screen.getByText('复制链接')); });
  expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('已变更'));
  expect(toast.success).not.toHaveBeenCalled();
});

it('plays the whole series in episode order and keeps the selected episode once', async () => {
  const completed = { ...task, status: 'completed' as const };
  vi.mocked(api.getDownloadTasksPaged).mockResolvedValueOnce({
    tasks: [completed], total: 3, page: 1, limit: 10,
  });
  vi.mocked(api.getCompletedPlaylist).mockResolvedValueOnce([
    { id: 'last', episode: '10', relativePath: '10.mp4' },
    completed,
    { id: 'second', episode: '2', relativePath: '2.mp4' },
  ]);
  await act(async () => { render(<DownloadsPage />); });
  await act(async () => { fireEvent.click(screen.getByText('已完成 (0)')); });
  await act(async () => { fireEvent.click(screen.getByText('播放')); });
  expect(api.getCompletedPlaylist).toHaveBeenCalledWith(task.title);
  expect((await screen.findByTestId('playlist')).textContent).toBe('01,2,10');
});
