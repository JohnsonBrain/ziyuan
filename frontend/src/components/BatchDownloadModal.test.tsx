// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';
import { ToastProvider } from './Toast';
import { BatchDownloadModal } from './BatchDownloadModal';
import type { DownloadTask, VideoDetail } from '../types';

afterEach(cleanup);

const detail = {
  vodName: '测试剧',
  sourceName: '源A',
  playlists: [
    { episodes: [{ name: '第1集', url: 'u1' }, { name: '第2集', url: 'u2' }] },
  ],
} as unknown as VideoDetail;

function renderModal() {
  const onSubmit = vi.fn().mockResolvedValue(undefined);
  const onClose = vi.fn();
  const onGoToDownloads = vi.fn();
  render(
    <ToastProvider>
      <BatchDownloadModal
        detail={detail}
        allSources={[]}
        existingTasks={[]}
        onClose={onClose}
        onSubmit={onSubmit}
        onGoToDownloads={onGoToDownloads}
      />
    </ToastProvider>
  );
  return { onSubmit, onClose };
}

describe('BatchDownloadModal', () => {
  it('defaults to selecting all episodes when nothing is downloaded', () => {
    renderModal();
    expect(screen.getByText('第1集')).toBeTruthy();
    expect(screen.getByText('第2集')).toBeTruthy();
    expect(screen.getByText(/开始下载 \(2\)/)).toBeTruthy();
  });

  it('toggles selection and submits the chosen episodes', async () => {
    const { onSubmit } = renderModal();

    fireEvent.click(screen.getByText('全不选'));
    expect(screen.getByText(/开始下载 \(0\)/)).toBeTruthy();

    fireEvent.click(screen.getByText('全选'));
    expect(screen.getByText(/开始下载 \(2\)/)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /开始下载/ }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    const [title, sourceName, episodes] = onSubmit.mock.calls[0];
    expect(title).toBe('测试剧');
    expect(sourceName).toBe('源A');
    expect(episodes).toHaveLength(2);
  });

  it('keeps manual choices and the current line across background task refreshes', async () => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const other = { from: 'b', playerName: '线路B', episodes: [
      { name: '第1集', url: 'shared' }, { name: '第2集', url: 'shared' },
    ] };
    const video = { ...detail, playlists: [...detail.playlists, other] };
    const modal = (tasks: DownloadTask[]) => (
      <ToastProvider>
        <BatchDownloadModal detail={video} existingTasks={tasks} onClose={vi.fn()}
          onSubmit={onSubmit} onGoToDownloads={vi.fn()} />
      </ToastProvider>
    );
    const view = render(modal([]));
    fireEvent.click(screen.getByText('线路B'));
    fireEvent.click(screen.getByRole('checkbox'));
    fireEvent.click(screen.getByText('第1集'));
    view.rerender(modal([{ title: '测试剧', episode: '02', status: 'completed' } as DownloadTask]));
    fireEvent.click(screen.getByText('开始下载 (1)'));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith('测试剧', '源A', [other.episodes[1]], false));
  });

  it('starts with no selection when all episodes are already queued or completed', () => {
    const tasks = ['completed', 'pending'].map((status, i) =>
      ({ title: '测试剧', episode: String(i + 1), status } as DownloadTask));
    render(
      <ToastProvider>
        <BatchDownloadModal detail={detail} existingTasks={tasks} onClose={vi.fn()}
          onSubmit={vi.fn()} onGoToDownloads={vi.fn()} />
      </ToastProvider>
    );
    expect(screen.getByText('开始下载 (0)')).toBeTruthy();
    fireEvent.click(screen.getByText('全选'));
    expect(screen.getByText('开始下载 (2)')).toBeTruthy();
  });

  it('supports selection without task data and anchors shift clicks to original positions', () => {
    render(
      <ToastProvider>
        <BatchDownloadModal detail={detail} onClose={vi.fn()} onSubmit={vi.fn()} onGoToDownloads={vi.fn()} />
      </ToastProvider>
    );
    fireEvent.click(screen.getByText('全不选'));
    fireEvent.click(screen.getByText('第1集'));
    fireEvent.click(screen.getByText('正序'));
    fireEvent.click(screen.getByText('第2集'), { shiftKey: true });
    expect(screen.getByText('开始下载 (2)')).toBeTruthy();
  });
});
