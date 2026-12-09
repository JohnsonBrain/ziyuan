// @vitest-environment jsdom
import { describe, it, expect } from 'vitest';
import { renderHook } from '@testing-library/react';
import type { DownloadTask } from '../types';
import { useDownloadTabTitle } from './useDownloadTabTitle';

function task(overrides: Partial<DownloadTask> & { id: string }): DownloadTask {
  const now = new Date('2024-01-01T00:00:00Z').toISOString();
  return {
    title: 'Show',
    episode: '第1集',
    sourceName: 'src',
    sourceUrl: '',
    filePath: '',
    tempDir: '',
    status: 'completed',
    totalSegments: 1,
    downloadedSegments: 1,
    totalBytes: 0,
    speedBytesSec: 0,
    progress: 100,
    errorMsg: '',
    createdAt: now,
    updatedAt: now,
    ...overrides,
  };
}

describe('useDownloadTabTitle', () => {
  it('shows active count and total speed while downloading', () => {
    const tasks = [
      task({ id: 'a', status: 'downloading', speedBytesSec: 2 * 1024 * 1024 }),
      task({ id: 'b', status: 'downloading', speedBytesSec: 1 * 1024 * 1024 }),
    ];
    renderHook(() => useDownloadTabTitle(tasks));
    expect(document.title).toBe('[3.00 MB/s] 下载中 (2) - 影视资源聚合');
  });

  it('counts merging tasks as active', () => {
    const tasks = [task({ id: 'm', status: 'merging' })];
    renderHook(() => useDownloadTabTitle(tasks));
    expect(document.title).toBe('[0 B/s] 下载中 (1) - 影视资源聚合');
  });

  it('falls back to the idle title when nothing is active', () => {
    renderHook(() => useDownloadTabTitle([task({ id: 'c', status: 'completed' })]));
    expect(document.title).toBe('下载管理中心 - 影视资源聚合');
  });

  it('restores the base title on unmount', () => {
    const { unmount } = renderHook(() => useDownloadTabTitle([]));
    unmount();
    expect(document.title).toBe('影视资源聚合');
  });
});
