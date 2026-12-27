import type { DownloadTask } from '../types';

export type FilterTab = 'all' | 'downloading' | 'completed' | 'failed' | 'other';
export type SortByField = 'createdAt' | 'progress' | 'speed' | 'size' | 'title';
export type SortOrder = 'desc' | 'asc';

export interface TaskCounts {
  all: number;
  downloading: number;
  completed: number;
  failed: number;
  other: number;
}

/** Count tasks into the download center's status buckets. */
export function computeTaskCounts(list: DownloadTask[]): TaskCounts {
  const counts = { all: list.length, downloading: 0, completed: 0, failed: 0, other: 0 };
  for (const { status } of list) {
    switch (status) {
      case 'downloading':
      case 'merging': counts.downloading++; break;
      case 'completed': counts.completed++; break;
      case 'failed': counts.failed++; break;
      case 'paused':
      case 'pending': counts.other++; break;
    }
  }
  return counts;
}

/** Compare two bucket counts for equality (used to avoid redundant state updates). */
export function sameTaskCounts(a: TaskCounts, b: TaskCounts): boolean {
  return (
    a.all === b.all &&
    a.downloading === b.downloading &&
    a.completed === b.completed &&
    a.failed === b.failed &&
    a.other === b.other
  );
}

/** Filter tasks by the active tab and a free-text query over title/episode/source. */
export function filterTasks(
  tasks: DownloadTask[],
  filterTab: FilterTab,
  searchText: string
): DownloadTask[] {
  const q = searchText.trim().toLowerCase();
  return tasks.filter((t) => {
    if (filterTab === 'downloading' && t.status !== 'downloading' && t.status !== 'merging') {
      return false;
    }
    if (filterTab === 'completed' && t.status !== 'completed') {
      return false;
    }
    if (filterTab === 'failed' && t.status !== 'failed') {
      return false;
    }
    if (filterTab === 'other' && t.status !== 'paused' && t.status !== 'pending') {
      return false;
    }

    if (q) {
      return (
        t.title.toLowerCase().includes(q) ||
        t.episode.toLowerCase().includes(q) ||
        t.sourceName.toLowerCase().includes(q)
      );
    }
    return true;
  });
}

/** Return a new array of tasks sorted by the given field and order. */
export function sortTasks(
  tasks: DownloadTask[],
  sortBy: SortByField,
  sortOrder: SortOrder
): DownloadTask[] {
  const list = [...tasks];
  list.sort((a, b) => {
    let cmp = 0;
    switch (sortBy) {
      case 'progress':
        cmp = (a.progress || 0) - (b.progress || 0);
        break;
      case 'speed': {
        const sA = a.speedBytesSec || 0;
        const sB = b.speedBytesSec || 0;
        const diff = Math.abs(sA - sB);
        const maxS = Math.max(sA, sB, 1);
        // Hysteresis: if speeds are within 150KB/s & 15%, keep a stable order by
        // creation time so cards do not jitter between live speed readings.
        if (diff < 150 * 1024 && diff / maxS < 0.15) {
          cmp = new Date(a.createdAt || 0).getTime() - new Date(b.createdAt || 0).getTime();
        } else {
          cmp = sA - sB;
        }
        break;
      }
      case 'size':
        cmp = (a.totalBytes || 0) - (b.totalBytes || 0);
        break;
      case 'title':
        cmp = a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' });
        if (cmp === 0) {
          cmp = a.episode.localeCompare(b.episode, undefined, { numeric: true, sensitivity: 'base' });
        }
        break;
      case 'createdAt':
      default:
        cmp = new Date(a.createdAt || 0).getTime() - new Date(b.createdAt || 0).getTime();
        break;
    }
    return sortOrder === 'desc' ? -cmp : cmp;
  });
  return list;
}
