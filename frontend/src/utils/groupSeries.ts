import type { DownloadTask } from '../types';
import type { GroupedSeries } from '../components/SeriesAccordionCard';
import { compareEpisodeNames } from './episode';
import type { SortByField, SortOrder } from './taskFilters';

const isMergeTask = (t: DownloadTask) =>
  t.sourceName === '本地合并' || t.episode.startsWith('【全集合并】');

const compareGroups = (a: GroupedSeries, b: GroupedSeries, sortBy: SortByField): number => {
  switch (sortBy) {
    case 'progress':
      return a.avgProgress - b.avgProgress;
    case 'speed': {
      const sA = a.speedBytesSec;
      const sB = b.speedBytesSec;
      const diff = Math.abs(sA - sB);
      const maxS = Math.max(sA, sB, 1);
      // Hysteresis: keep groups stable when speeds are within ~200KB/s and 15%.
      if (diff < 200 * 1024 && diff / maxS < 0.15) {
        return a.latestCreatedAt - b.latestCreatedAt;
      }
      return sA - sB;
    }
    case 'size':
      return a.totalBytes - b.totalBytes;
    case 'title':
      return a.title.localeCompare(b.title, undefined, { numeric: true, sensitivity: 'base' });
    case 'createdAt':
    default:
      return a.latestCreatedAt - b.latestCreatedAt;
  }
};

/** Group tasks by series title, aggregate their stats and sort both episodes and groups. */
export function groupSeries(
  tasks: DownloadTask[],
  sortBy: SortByField,
  sortOrder: SortOrder
): GroupedSeries[] {
  const map = new Map<string, DownloadTask[]>();
  for (const task of tasks) {
    const list = map.get(task.title) || [];
    list.push(task);
    map.set(task.title, list);
  }

  const result: GroupedSeries[] = [];

  for (const [title, groupTasks] of map.entries()) {
    // Regular episodes first (naturally sorted), full-series merge tasks last.
    const normalEpisodes = groupTasks
      .filter((t) => !isMergeTask(t))
      .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    const mergeTasks = groupTasks
      .filter((t) => isMergeTask(t))
      .sort((a, b) => compareEpisodeNames(a.episode, b.episode));
    const sorted = [...normalEpisodes, ...mergeTasks];

    // Exclude full-series merge tasks from episode stats to avoid inflating counts.
    const statsPool = normalEpisodes.length > 0 ? normalEpisodes : sorted;

    let completed = 0;
    let active = 0;
    let failed = 0;
    let paused = 0;
    let bytes = 0;
    let dlSegs = 0;
    let totSegs = 0;
    let speed = 0;
    let progressSum = 0;
    let latestTime = 0;
    const sourcesSet = new Set<string>();

    for (const t of statsPool) {
      if (t.status === 'completed') completed++;
      else if (t.status === 'downloading' || t.status === 'merging') active++;
      else if (t.status === 'failed') failed++;
      else if (t.status === 'paused') paused++;

      bytes += t.totalBytes || 0;
      dlSegs += t.downloadedSegments || 0;
      totSegs += t.totalSegments || 0;
      if (t.status === 'downloading') {
        speed += t.speedBytesSec || 0;
      }
      progressSum += t.progress || 0;
      const taskTime = new Date(t.createdAt || 0).getTime();
      if (taskTime > latestTime) latestTime = taskTime;
      if (t.sourceName) sourcesSet.add(t.sourceName);
    }

    for (const t of mergeTasks) {
      const taskTime = new Date(t.createdAt || 0).getTime();
      if (taskTime > latestTime) latestTime = taskTime;
      if (normalEpisodes.length > 0 && t.status === 'merging') {
        active++;
      }
    }

    result.push({
      title,
      tasks: sorted,
      totalEpisodes: statsPool.length,
      completedCount: completed,
      activeCount: active,
      failedCount: failed,
      pausedCount: paused,
      totalBytes: bytes,
      downloadedSegments: dlSegs,
      totalSegments: totSegs,
      speedBytesSec: speed,
      avgProgress: statsPool.length > 0 ? progressSum / statsPool.length : 0,
      isAllCompleted: completed === statsPool.length && statsPool.length > 0,
      sourceNames: Array.from(sourcesSet),
      latestCreatedAt: latestTime,
    });
  }

  result.sort((a, b) => {
    const cmp = compareGroups(a, b, sortBy);
    return sortOrder === 'desc' ? -cmp : cmp;
  });

  return result;
}
