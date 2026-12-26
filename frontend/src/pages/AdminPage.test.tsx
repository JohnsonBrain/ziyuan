// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { AdminStats, AdminUserPage, SystemHealthReport } from '../types';
import { AdminPage } from './AdminPage';

vi.mock('../services/api', () => ({ api: {
  getAdminStats: vi.fn(), getAdminUsers: vi.fn(), getSystemHealth: vi.fn(), updateAdminUserStatus: vi.fn(),
} }));
vi.mock('../context/AuthContext', () => ({ useAuth: () => ({ user: { id: 'root' }, isAdmin: true }) }));
vi.mock('../components/Toast', () => ({ useToast: () => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }) }));

const stats: AdminStats = {
  totalUsers: 12, activeUsers: 9, totalSources: 20, enabledSources: 15, checkedSources: 11, onlineSources: 7,
  averageLatencyMs: 90, totalTasks: 0, activeTasks: 0, completedTasks: 0, totalStorageBytes: 0,
  memoryAllocMb: 20, goroutines: 14, uptimeSeconds: 60,
};
const report: SystemHealthReport = {
  overallStatus: 'critical', overallScore: 80, items: [], summary: '有异常', diagnosedAt: '',
};
function page(username: string, number = 1, status = 1): AdminUserPage {
  return {
    page: number, pageSize: 10, counts: { all: 12, user: 11, admin: 1 }, total: 12,
    users: [{ username, id: username, role: 'user', status, createdAt: '2026-12-26', updatedAt: '2026-12-26' }],
  };
}

beforeEach(() => {
  vi.mocked(api.getAdminStats).mockResolvedValue(stats);
  vi.mocked(api.getSystemHealth).mockResolvedValue(report);
  vi.mocked(api.getAdminUsers).mockResolvedValue(page('Alice'));
});
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

it('shows statistics during a slow diagnostic, reports failure and supports retry', async () => {
  let fail!: (err: Error) => void;
  vi.mocked(api.getSystemHealth).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
  render(<AdminPage />);
  expect(await screen.findByText('已测 11 / 已启用 15 个')).toBeTruthy();
  expect(screen.getByText('7')).toBeTruthy();
  expect(screen.getByText('服务状态 · 体检中')).toBeTruthy();
  expect(api.getAdminUsers).not.toHaveBeenCalled();
  await act(async () => fail(new Error('网络中断')));
  expect(screen.getByRole('alert').textContent).toContain('网络中断');
  expect(screen.getByText('服务状态 · 未知')).toBeTruthy();
  fireEvent.click(screen.getByText('重新体检'));
  expect(await screen.findByText('服务状态 · 异常')).toBeTruthy();
  expect(api.getAdminStats).toHaveBeenCalledTimes(1);
});

it('cancels obsolete pages, trims and debounces searches, and resets pagination', async () => {
  let finish!: (value: AdminUserPage) => void;
  vi.mocked(api.getAdminUsers).mockResolvedValueOnce(page('Alice'))
    .mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
    .mockResolvedValue(page('王小明'));
  render(<AdminPage />);
  fireEvent.click(screen.getByText('用户权限管理'));
  await screen.findByText('Alice');
  fireEvent.click(screen.getByText('下一页'));
  const second = vi.mocked(api.getAdminUsers).mock.calls[1];
  expect(second.slice(0, 4)).toEqual([2, 10, 'all', '']);
  const input = screen.getByPlaceholderText('搜索用户名...');
  fireEvent.change(input, { target: { value: '王' } });
  fireEvent.change(input, { target: { value: ' 王小明 ' } });
  expect(second[4]?.aborted).toBe(true);
  await screen.findByText('王小明');
  expect(api.getAdminUsers).toHaveBeenCalledTimes(3);
  expect(vi.mocked(api.getAdminUsers).mock.calls[2].slice(0, 4)).toEqual([1, 10, 'all', '王小明']);
  await act(async () => finish(page('迟到的用户', 2)));
  expect(screen.queryByText('迟到的用户')).toBeNull();
  fireEvent.click(screen.getByText('仅管理员'));
  await waitFor(() => expect(api.getAdminUsers).toHaveBeenLastCalledWith(1, 10, 'admin', '王小明', expect.anything()));
});

it('distinguishes list failure from empty results and refreshes after changing an account', async () => {
  vi.mocked(api.getAdminUsers).mockRejectedValueOnce(new Error('查询失败'))
    .mockResolvedValueOnce(page('Alice')).mockResolvedValue(page('Alice', 1, 0));
  render(<AdminPage />);
  fireEvent.click(screen.getByText('用户权限管理'));
  expect((await screen.findByRole('alert')).textContent).toContain('查询失败');
  expect(screen.queryByText('未找到符合条件的用户')).toBeNull();
  fireEvent.click(screen.getByText('重试'));
  fireEvent.click(await screen.findByTitle('禁用用户'));
  expect(await screen.findByTitle('解禁用户')).toBeTruthy();
  expect(api.updateAdminUserStatus).toHaveBeenCalledWith('Alice', 0);
  expect(api.getAdminStats).toHaveBeenCalledTimes(2);
  expect(api.getSystemHealth).toHaveBeenCalledTimes(1);
});
