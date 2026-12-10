// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';
import { ToastProvider } from './Toast';
import { BatchDownloadModal } from './BatchDownloadModal';
import type { VideoDetail } from '../types';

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
});
