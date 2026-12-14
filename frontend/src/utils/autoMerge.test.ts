import { describe, it, expect, beforeEach, vi } from 'vitest';
import type { DownloadTask } from '../types';

vi.mock('../services/api', () => ({
  api: { mergeEpisodes: vi.fn() },
}));

import { api } from '../services/api';
import {
  getAutoMergeBatches,
  registerAutoMergeBatch,
  removeAutoMergeBatch,
  replaceTaskIdInBatches,
  processAutoMergeBatches,
} from './autoMerge';

const mergeEpisodes = api.mergeEpisodes as unknown as ReturnType<typeof vi.fn>;

function installMemoryStorage() {
  const store = new Map<string, string>();
  const storage = {
    getItem: (k: string) => (store.has(k) ? store.get(k)! : null),
    setItem: (k: string, v: string) => {
      store.set(k, String(v));
    },
    removeItem: (k: string) => {
      store.delete(k);
    },
    clear: () => store.clear(),
    key: (i: number) => Array.from(store.keys())[i] ?? null,
    get length() {
      return store.size;
    },
  };
  (globalThis as unknown as { localStorage: Storage }).localStorage = storage as unknown as Storage;
}

function makeTask(overrides: Partial<DownloadTask>): DownloadTask {
  const now = new Date().toISOString();
  return {
    id: 'id',
    title: 'Show',
    episode: '第1集',
    sourceName: 'src',
    sourceUrl: '',
    filePath: '',
    tempDir: '',
    status: 'completed',
    totalSegments: 1,
    downloadedSegments: 1,
    totalBytes: 1,
    speedBytesSec: 0,
    progress: 100,
    errorMsg: '',
    createdAt: now,
    updatedAt: now,
    ...overrides,
  };
}

beforeEach(() => {
  installMemoryStorage();
  mergeEpisodes.mockReset();
});

describe('autoMerge batch registry', () => {
  it('starts empty', () => {
    expect(getAutoMergeBatches()).toEqual([]);
  });

  it('ignores registrations with fewer than 2 tasks', () => {
    registerAutoMergeBatch('Show', ['a']);
    expect(getAutoMergeBatches()).toHaveLength(0);
  });

  it('creates a batch for 2+ tasks', () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    const batches = getAutoMergeBatches();
    expect(batches).toHaveLength(1);
    expect(batches[0].taskIds).toEqual(['a', 'b']);
  });

  it('unions task ids and preserves createdAt when the same download is extended', () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    const createdAt = getAutoMergeBatches()[0].createdAt;

    registerAutoMergeBatch('Show', ['b', 'c']);
    const batches = getAutoMergeBatches();
    expect(batches).toHaveLength(1);
    expect(new Set(batches[0].taskIds)).toEqual(new Set(['a', 'b', 'c']));
    expect(batches[0].createdAt).toBe(createdAt);
  });

  it('removes a batch by id', () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    const id = getAutoMergeBatches()[0].id;
    removeAutoMergeBatch(id);
    expect(getAutoMergeBatches()).toHaveLength(0);
  });

  it('replaces a task id in all batches', () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    replaceTaskIdInBatches('a', 'a2');
    expect(getAutoMergeBatches()[0].taskIds).toContain('a2');
    expect(getAutoMergeBatches()[0].taskIds).not.toContain('a');
  });
});

describe('processAutoMergeBatches', () => {
  it('retains episodes added to the same batch during a merge', async () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    mergeEpisodes.mockImplementationOnce(async () => {
      registerAutoMergeBatch('Show', ['b', 'c']);
    });
    await processAutoMergeBatches([makeTask({ id: 'a' }), makeTask({ id: 'b' })]);
    expect(getAutoMergeBatches()[0].taskIds).toEqual(['a', 'b', 'c']);
  });

  it('triggers a merge once every task is completed, then clears the batch', async () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    mergeEpisodes.mockResolvedValue({});
    const onTriggered = vi.fn();
    const allTasks = [makeTask({ id: 'a' }), makeTask({ id: 'b' })];

    await processAutoMergeBatches(allTasks, onTriggered);

    expect(mergeEpisodes).toHaveBeenCalledTimes(1);
    expect(onTriggered).toHaveBeenCalledWith('Show');
    expect(getAutoMergeBatches()).toHaveLength(0);
  });

  it('keeps the batch while tasks are still incomplete', async () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    const allTasks = [makeTask({ id: 'a' }), makeTask({ id: 'b', status: 'downloading' })];

    await processAutoMergeBatches(allTasks);

    expect(mergeEpisodes).not.toHaveBeenCalled();
    expect(getAutoMergeBatches()).toHaveLength(1);
  });

  it('drops the batch without re-merging when a merge task already exists in the backend', async () => {
    registerAutoMergeBatch('Show', ['a', 'b']);
    const allTasks = [
      makeTask({ id: 'a' }),
      makeTask({ id: 'b' }),
      makeTask({ id: 'merged', episode: '第1-2集合并', sourceName: '本地合并', status: 'merging' }),
    ];

    await processAutoMergeBatches(allTasks);

    expect(mergeEpisodes).not.toHaveBeenCalled();
    expect(getAutoMergeBatches()).toHaveLength(0);
  });
});
