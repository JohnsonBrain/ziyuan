import { describe, it, expect } from 'vitest';
import type { DownloadTask } from '../types';
import { filterTasks, sortTasks, computeTaskCounts, sameTaskCounts } from './taskFilters';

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

describe('filterTasks', () => {
  const tasks = [
    task({ id: 'dl', status: 'downloading', title: 'Alpha', episode: '第1集' }),
    task({ id: 'mg', status: 'merging', title: 'Alpha', episode: '第2集' }),
    task({ id: 'cp', status: 'completed', title: 'Beta', sourceName: 'Blue' }),
    task({ id: 'fl', status: 'failed', title: 'Beta' }),
    task({ id: 'pa', status: 'paused', title: 'Gamma' }),
    task({ id: 'pe', status: 'pending', title: 'Gamma' }),
  ];

  it('returns everything for tab "all" with no query', () => {
    expect(filterTasks(tasks, 'all', '')).toHaveLength(6);
  });

  it('treats merging as part of the downloading tab', () => {
    const ids = filterTasks(tasks, 'downloading', '').map((t) => t.id);
    expect(ids).toEqual(['dl', 'mg']);
  });

  it('groups paused and pending under the other tab', () => {
    const ids = filterTasks(tasks, 'other', '').map((t) => t.id);
    expect(ids).toEqual(['pa', 'pe']);
  });

  it('matches the search query across title, episode and source', () => {
    expect(filterTasks(tasks, 'all', 'alpha').map((t) => t.id)).toEqual(['dl', 'mg']);
    expect(filterTasks(tasks, 'all', '第2集').map((t) => t.id)).toEqual(['mg']);
    expect(filterTasks(tasks, 'all', 'blue').map((t) => t.id)).toEqual(['cp']);
  });

  it('trims and lowercases the query', () => {
    expect(filterTasks(tasks, 'all', '  ALPHA  ')).toHaveLength(2);
  });
});

describe('sortTasks', () => {
  it('sorts by progress ascending and descending', () => {
    const tasks = [task({ id: 'a', progress: 50 }), task({ id: 'b', progress: 10 })];
    expect(sortTasks(tasks, 'progress', 'asc').map((t) => t.id)).toEqual(['b', 'a']);
    expect(sortTasks(tasks, 'progress', 'desc').map((t) => t.id)).toEqual(['a', 'b']);
  });

  it('sorts titles with natural numeric ordering', () => {
    const tasks = [task({ id: 'a', title: '第10集' }), task({ id: 'b', title: '第2集' })];
    expect(sortTasks(tasks, 'title', 'asc').map((t) => t.id)).toEqual(['b', 'a']);
  });

  it('sorts by size', () => {
    const tasks = [task({ id: 'a', totalBytes: 300 }), task({ id: 'b', totalBytes: 100 })];
    expect(sortTasks(tasks, 'size', 'asc').map((t) => t.id)).toEqual(['b', 'a']);
  });

  it('sorts speed by magnitude when readings differ enough', () => {
    const tasks = [task({ id: 'a', speedBytesSec: 500000 }), task({ id: 'b', speedBytesSec: 1000 })];
    expect(sortTasks(tasks, 'speed', 'asc').map((t) => t.id)).toEqual(['b', 'a']);
  });

  it('sorts by createdAt', () => {
    const tasks = [
      task({ id: 'new', createdAt: '2024-02-01T00:00:00Z' }),
      task({ id: 'old', createdAt: '2024-01-01T00:00:00Z' }),
    ];
    expect(sortTasks(tasks, 'createdAt', 'asc').map((t) => t.id)).toEqual(['old', 'new']);
  });

  it('does not mutate the input array', () => {
    const tasks = [task({ id: 'a', progress: 10 }), task({ id: 'b', progress: 90 })];
    const before = tasks.map((t) => t.id);
    sortTasks(tasks, 'progress', 'asc');
    expect(tasks.map((t) => t.id)).toEqual(before);
  });
});

describe('computeTaskCounts', () => {
  it('buckets tasks by status', () => {
    const tasks = [
      task({ id: '1', status: 'downloading' }),
      task({ id: '2', status: 'merging' }),
      task({ id: '3', status: 'completed' }),
      task({ id: '4', status: 'failed' }),
      task({ id: '5', status: 'paused' }),
      task({ id: '6', status: 'pending' }),
    ];
    expect(computeTaskCounts(tasks)).toEqual({
      all: 6,
      downloading: 2,
      completed: 1,
      failed: 1,
      other: 2,
    });
  });
});

describe('sameTaskCounts', () => {
  it('compares bucket counts field by field', () => {
    const a = { all: 3, downloading: 1, completed: 1, failed: 0, other: 1 };
    expect(sameTaskCounts(a, { ...a })).toBe(true);
    expect(sameTaskCounts(a, { ...a, completed: 2 })).toBe(false);
  });
});
