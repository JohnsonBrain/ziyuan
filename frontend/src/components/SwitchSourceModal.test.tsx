// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup, waitFor } from '@testing-library/react';
import { ToastProvider } from './Toast';
import { SwitchSourceModal } from './SwitchSourceModal';
import type { DownloadTask } from '../types';

vi.mock('../services/api', () => ({
  api: { searchVideos: vi.fn(), getVideoDetail: vi.fn(), switchTaskSource: vi.fn() },
}));
import { api } from '../services/api';

const searchVideos = api.searchVideos as unknown as ReturnType<typeof vi.fn>;
const getVideoDetail = api.getVideoDetail as unknown as ReturnType<typeof vi.fn>;
const switchTaskSource = api.switchTaskSource as unknown as ReturnType<typeof vi.fn>;

const task = {
  id: 't1',
  title: 'Show',
  episode: '第1集',
  sourceName: '原失败站',
  sourceUrl: 'http://orig/1.m3u8',
  filePath: '',
  tempDir: '',
  status: 'failed',
  totalSegments: 1,
  downloadedSegments: 0,
  totalBytes: 0,
  speedBytesSec: 0,
  progress: 0,
  errorMsg: '',
  createdAt: new Date('2024-01-01T00:00:00Z').toISOString(),
  updatedAt: new Date('2024-01-01T00:00:00Z').toISOString(),
} as DownloadTask;

beforeEach(() => {
  searchVideos.mockReset();
  getVideoDetail.mockReset();
  switchTaskSource.mockReset();
  searchVideos.mockResolvedValue({
    results: [
      { title: 'Show', sources: [{ sourceId: 's1', sourceName: '备用站', vodId: 'v1' }] },
    ],
  });
  getVideoDetail.mockResolvedValue({
    playlists: [{ episodes: [{ name: '第1集', url: 'http://e1.m3u8' }] }],
  });
  switchTaskSource.mockResolvedValue({});
});

afterEach(cleanup);

function renderModal() {
  const onClose = vi.fn();
  const onSuccess = vi.fn();
  render(
    <ToastProvider>
      <SwitchSourceModal task={task} onClose={onClose} onSuccess={onSuccess} />
    </ToastProvider>
  );
  return { onClose, onSuccess };
}

describe('SwitchSourceModal', () => {
  it('auto-selects an alternative source and switches on confirm', async () => {
    const { onClose, onSuccess } = renderModal();

    await waitFor(() => expect(getVideoDetail).toHaveBeenCalledWith('s1', 'v1'));

    const btn = screen.getByRole('button', { name: /确认换源并启动下载/ }) as HTMLButtonElement;
    await waitFor(() => expect(btn.disabled).toBe(false));
    fireEvent.click(btn);

    await waitFor(() =>
      expect(switchTaskSource).toHaveBeenCalledWith('t1', '备用站', 'http://e1.m3u8')
    );
    expect(onSuccess).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it('shows an empty state when no alternative sources are found', async () => {
    searchVideos.mockResolvedValue({ results: [] });
    renderModal();
    expect(await screen.findByText('未能检索到该影片的其他可用聚合线路')).toBeTruthy();
  });
});
