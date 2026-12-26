// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { Settings, SystemInfo } from '../types';
import { SettingsPage } from './SettingsPage';

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock('../components/Toast', () => ({ useToast: () => toast }));
vi.mock('../services/api', () => ({ api: {
  getSettings: vi.fn(), getSystemInfo: vi.fn(), getTempStats: vi.fn(),
  updateSettings: vi.fn(), testDirectory: vi.fn(), testFFmpeg: vi.fn(),
} }));

const settings: Settings = {
  downloadDir: './media', maxConcurrentTasks: 18, maxThreadsPerTask: 1,
  enableFFmpeg: true, ffmpegPath: 'ffmpeg', allowRegistration: false,
  minFreeDiskGB: 0, maxDownloadSpeedMB: 0.003125, jwtSecret: '******',
};
const info = { downloadDir: settings.downloadDir, hasFFmpeg: true };

beforeEach(() => {
  vi.mocked(api.getSettings).mockResolvedValue(settings);
  vi.mocked(api.getSystemInfo).mockResolvedValue(info);
  vi.mocked(api.getTempStats).mockResolvedValue({
    totalFolders: 2, totalBytes: 124, totalFormat: '124 B',
    orphanedFolders: 1, orphanedBytes: 4, orphanedFormat: '4 B',
  });
});
afterEach(() => { cleanup(); vi.resetAllMocks(); });

it('never offers a default form after a failed read and retries only settings', async () => {
  vi.mocked(api.getSettings).mockRejectedValueOnce(new Error('offline'));
  render(<SettingsPage />);
  const retry = await screen.findByText('重新加载配置');
  expect(screen.queryByText('保存系统配置')).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByDisplayValue('./media')).toBeTruthy();
  expect(api.getSettings).toHaveBeenCalledTimes(2);
  expect(api.getTempStats).toHaveBeenCalledTimes(1);
  expect(api.getSystemInfo).toHaveBeenCalledTimes(1);
});

it('keeps edits across failed optional requests and independent retries', async () => {
  vi.mocked(api.getSystemInfo).mockRejectedValueOnce(new Error('offline'));
  vi.mocked(api.getTempStats).mockRejectedValueOnce(new Error('busy'));
  render(<SettingsPage />);
  fireEvent.change(await screen.findByLabelText('本地下载目录'), { target: { value: './draft' } });
  expect(screen.getByText('./media')).toBeTruthy();
  expect(screen.getByText(/分片缓存统计失败/)).toBeTruthy();
  expect(screen.queryByText('0 B')).toBeNull();
  fireEvent.click(screen.getByText('重新检测'));
  fireEvent.click(screen.getByTitle('刷新缓存统计'));
  expect(await screen.findByText('124 B')).toBeTruthy();
  expect(screen.getByText(/已就绪/)).toBeTruthy();
  expect(screen.getByDisplayValue('./draft')).toBeTruthy();
  expect(api.getSettings).toHaveBeenCalledTimes(1);
});

it('saves only changed fields without waiting for a slow probe or accepting its stale result', async () => {
  let finish!: (info: SystemInfo) => void;
  vi.mocked(api.getSystemInfo).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  vi.mocked(api.getSystemInfo).mockRejectedValueOnce(new Error('busy'));
  vi.mocked(api.updateSettings).mockResolvedValueOnce({ ...settings, downloadDir: './new', maxDownloadSpeedMB: 25 });
  render(<SettingsPage />);
  fireEvent.change(await screen.findByLabelText('本地下载目录'), { target: { value: ' ./new ' } });
  fireEvent.click(screen.getByText('保存系统配置'));
  expect(await screen.findByDisplayValue('./new')).toBeTruthy();
  expect(screen.getByDisplayValue('25')).toBeTruthy();
  expect(api.updateSettings).toHaveBeenCalledWith({ downloadDir: ' ./new ' });
  expect(api.getTempStats).toHaveBeenCalledTimes(2);
  await act(async () => finish(info));
  expect(screen.getByText('重新检测')).toBeTruthy();
  expect(toast.success).toHaveBeenCalledTimes(1);
  expect(toast.error).not.toHaveBeenCalled();
});

it('preserves the draft after a failed save and avoids rescanning on a limit change', async () => {
  vi.mocked(api.updateSettings).mockRejectedValueOnce(new Error('retry'))
    .mockResolvedValueOnce({ ...settings, maxDownloadSpeedMB: 0 });
  render(<SettingsPage />);
  fireEvent.click(await screen.findByText('不限速'));
  await act(async () => { fireEvent.click(screen.getByText('保存系统配置')); });
  expect(toast.error).toHaveBeenCalledTimes(1);
  await act(async () => { fireEvent.click(screen.getByText('保存系统配置')); });
  expect(vi.mocked(api.updateSettings).mock.calls).toEqual([[{ maxDownloadSpeedMB: 0 }], [{ maxDownloadSpeedMB: 0 }]]);
  expect(api.getTempStats).toHaveBeenCalledTimes(1);
  expect(api.getSystemInfo).toHaveBeenCalledTimes(1);
});

it('does not validate an empty directory or show a failed probe as a success', async () => {
  vi.mocked(api.testDirectory).mockResolvedValueOnce({ valid: false, path: './new' });
  render(<SettingsPage />);
  const field = await screen.findByLabelText('本地下载目录');
  fireEvent.change(field, { target: { value: '' } });
  fireEvent.click(screen.getByText('测试目录权限'));
  expect(api.testDirectory).not.toHaveBeenCalled();
  fireEvent.change(field, { target: { value: './new' } });
  await act(async () => { fireEvent.click(screen.getByText('测试目录权限')); });
  expect(toast.error).toHaveBeenCalledTimes(1);
  expect(toast.success).not.toHaveBeenCalled();
  expect(api.getSystemInfo).toHaveBeenCalledTimes(1);
});
