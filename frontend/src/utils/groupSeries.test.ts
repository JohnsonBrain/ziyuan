import { describe, it, expect } from 'vitest';
import type { DownloadTask } from '../types';
import { groupSeries } from './groupSeries';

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
    totalBytes: 100,
    speedBytesSec: 0,
    progress: 100,
    errorMsg: '',
    createdAt: now,
    updatedAt: now,
    ...overrides,
  };
}

describe('groupSeries', () => {
  it('groups tasks by title and aggregates stats', () => {
    const tasks = [
      task({ id: 'a1', title: 'Alpha', episode: '第1集', status: 'completed', totalBytes: 100 }),
      task({ id: 'a2', title: 'Alpha', episode: '第2集', status: 'downloading', totalBytes: 200, speedBytesSec: 500 }),
      task({ id: 'b1', title: 'Beta', episode: '第1集', status: 'failed', totalBytes: 50 }),
    ];

    const groups = groupSeries(tasks, 'title', 'asc');
    expect(groups).toHaveLength(2);

    const alpha = groups.find((g) => g.title === 'Alpha')!;
    expect(alpha.totalEpisodes).toBe(2);
    expect(alpha.completedCount).toBe(1);
    expect(alpha.activeCount).toBe(1);
    expect(alpha.totalBytes).toBe(300);
    expect(alpha.speedBytesSec).toBe(500);
    expect(alpha.isAllCompleted).toBe(false);
    // episodes sorted naturally
    expect(alpha.tasks.map((t) => t.id)).toEqual(['a1', 'a2']);

    const beta = groups.find((g) => g.title === 'Beta')!;
    expect(beta.failedCount).toBe(1);
  });

  it('marks a fully completed series and flags all-completed', () => {
    const tasks = [
      task({ id: 'a1', title: 'Alpha', episode: '第1集', status: 'completed' }),
      task({ id: 'a2', title: 'Alpha', episode: '第2集', status: 'completed' }),
    ];
    const [alpha] = groupSeries(tasks, 'createdAt', 'asc');
    expect(alpha.isAllCompleted).toBe(true);
    expect(alpha.completedCount).toBe(2);
  });

  it('appends full-series merge tasks last and excludes them from episode counts', () => {
    const tasks = [
      task({ id: 'e1', title: 'Alpha', episode: '第1集', status: 'completed' }),
      task({ id: 'e2', title: 'Alpha', episode: '第2集', status: 'completed' }),
      task({
        id: 'm',
        title: 'Alpha',
        episode: '第1-2集合并',
        sourceName: '本地合并',
        status: 'merging',
      }),
    ];
    const [alpha] = groupSeries(tasks, 'createdAt', 'asc');
    expect(alpha.totalEpisodes).toBe(2);
    expect(alpha.activeCount).toBe(1);
    expect(alpha.tasks[alpha.tasks.length - 1].id).toBe('m');
  });

  it('sorts groups by title in ascending order', () => {
    const tasks = [
      task({ id: 'b', title: 'Beta', episode: '第1集' }),
      task({ id: 'a', title: 'Alpha', episode: '第1集' }),
    ];
    const groups = groupSeries(tasks, 'title', 'asc');
    expect(groups.map((g) => g.title)).toEqual(['Alpha', 'Beta']);
  });

  it('counts a standalone active merge only once', () => {
    const [group] = groupSeries([
      task({ id: 'merge', sourceName: '本地合并', status: 'merging' }),
    ], 'createdAt', 'desc');
    expect(group.activeCount).toBe(1);
  });
});
