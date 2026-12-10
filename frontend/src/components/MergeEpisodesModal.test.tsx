// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { ToastProvider } from './Toast';
import { MergeEpisodesModal } from './MergeEpisodesModal';
import type { DownloadTask } from '../types';

vi.mock('../services/api', () => ({ api: { mergeEpisodes: vi.fn() } }));
import { api } from '../services/api';

const mergeEpisodes = api.mergeEpisodes as unknown as ReturnType<typeof vi.fn>;

function task(id: string, episode: string, title = '测试剧'): DownloadTask {
  const now = new Date('2024-01-01T00:00:00Z').toISOString();
  return {
    id,
    title,
    episode,
    sourceName: 'src',
    sourceUrl: '',
    filePath: `/tmp/${id}.mp4`,
    tempDir: '',
    status: 'completed',
    totalSegments: 1,
    downloadedSegments: 1,
    totalBytes: 100,
    speedBytesSec: 0,
    progress: 100,
    errorMsg: '',
    createdAt: now,
    updatedAt: now,
  };
}

beforeEach(() => {
  mergeEpisodes.mockReset();
  mergeEpisodes.mockResolvedValue({});
});
afterEach(cleanup);

function renderModal(completedTasks: DownloadTask[]) {
  const onClose = vi.fn();
  const onSuccess = vi.fn();
  render(
    <ToastProvider>
      <MergeEpisodesModal completedTasks={completedTasks} onClose={onClose} onSuccess={onSuccess} />
    </ToastProvider>
  );
  return { onClose, onSuccess };
}

describe('MergeEpisodesModal', () => {
  it('shows an empty state when there is nothing to merge', () => {
    renderModal([]);
    expect(screen.getByText('暂无可供合并的已完成剧集')).toBeTruthy();
  });

  it('merges selected episodes via api and fires callbacks', async () => {
    const { onClose, onSuccess } = renderModal([task('a', '第1集'), task('b', '第2集')]);
    fireEvent.click(screen.getByRole('button', { name: /开始按序合并/ }));
    await Promise.resolve();
    await Promise.resolve();
    expect(mergeEpisodes).toHaveBeenCalledTimes(1);
    const [, taskIds] = mergeEpisodes.mock.calls[0];
    expect(taskIds).toEqual(['a', 'b']);
    expect(onSuccess).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it('disables merging when fewer than 2 episodes exist for the title', () => {
    renderModal([task('only', '第1集')]);
    const btn = screen.getByRole('button', { name: /开始按序合并/ }) as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
    fireEvent.click(btn);
    expect(mergeEpisodes).not.toHaveBeenCalled();
  });
});
