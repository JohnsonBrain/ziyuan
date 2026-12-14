// @vitest-environment jsdom
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { DownloadEvent, DownloadTask } from '../types';
import { useDownloadActivity } from './useDownloadActivity';

vi.mock('../services/api', () => ({
  api: { getDownloadTasks: vi.fn(), subscribeDownloadEvents: vi.fn(() => vi.fn()) },
}));
vi.mock('../components/Toast', () => {
  const toast = { success: vi.fn(), error: vi.fn() };
  return { useToast: () => toast };
});

function delayedTasks() {
  let resolve!: (tasks: DownloadTask[]) => void;
  vi.mocked(api.getDownloadTasks).mockReturnValueOnce(new Promise(done => { resolve = done; }));
  return (id: string) => resolve([{ id, status: 'downloading' } as DownloadTask]);
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('download activity', () => {
  it('combines a delayed list with newer events and removes queued retries', async () => {
    const finish = delayedTasks();
    const { result } = renderHook(() => useDownloadActivity('alice', vi.fn()));
    const receive = vi.mocked(api.subscribeDownloadEvents).mock.calls[0][0];
    const emit = (taskId: string, status: DownloadEvent['status']) =>
      act(() => receive({ taskId, status, progress: 0, title: 'show', episode: taskId }));
    emit('old', 'paused');
    emit('new', 'merging');
    await act(async () => finish('old'));
    expect(result.current.count).toBe(1);
    expect(result.current.tasks?.[0].status).toBe('paused');
    emit('new', 'pending');
    expect(result.current.count).toBe(0);
  });

  it('discards the old account response after switching users', async () => {
    const alice = delayedTasks();
    const bob = delayedTasks();
    const { result, rerender } = renderHook((id: string) => useDownloadActivity(id, vi.fn()), { initialProps: 'alice' });
    rerender('bob');
    await act(async () => bob('bob-task'));
    await act(async () => alice('alice-task'));
    expect(result.current.tasks?.[0].id).toBe('bob-task');
  });
});
