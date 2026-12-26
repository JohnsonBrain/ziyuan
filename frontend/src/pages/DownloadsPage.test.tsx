// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { DownloadTask } from '../types';
import { DownloadsPage } from './DownloadsPage';

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock('../services/api', () => ({
  api: {
    getDownloadTasks: vi.fn(), getDownloadTasksPaged: vi.fn(), getDiskSpace: vi.fn(), updateSettings: vi.fn(),
    getMediaToken: vi.fn(), subscribeDownloadEvents: vi.fn(() => vi.fn()), batchActionTasks: vi.fn(),
  },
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
