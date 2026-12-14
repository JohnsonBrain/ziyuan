import { getErrorMessage } from './error';
import { DownloadTask } from '../types';
import { api } from '../services/api';

export interface AutoMergeBatch {
  id: string;
  userId?: string;
  title: string;
  taskIds: string[];
  outputName?: string;
  createdAt: number;
}

const STORAGE_KEY = 'zy_auto_merge_batches';
// Global in-flight set to prevent duplicate concurrent merge requests from App and DownloadsPage
const inFlightBatches = new Set<string>();

export function getAutoMergeBatches(): AutoMergeBatch[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    return raw ? JSON.parse(raw) : [];
  } catch {
    return [];
  }
}

const MAX_BATCH_AGE_MS = 3 * 24 * 3600 * 1000;

export function registerAutoMergeBatch(
  title: string,
  taskIds: string[],
  outputName?: string,
  userId?: string
) {
  taskIds = Array.from(new Set(taskIds));
  if (taskIds.length < 2) return;
  const batches = getAutoMergeBatches().filter((b) => Date.now() - b.createdAt <= MAX_BATCH_AGE_MS);
  // Merge into an existing batch only when this exact download is already registered
  // (both App and DownloadsPage register the same task ids). Matching on the title
  // alone used to overwrite the pending batch's task ids, so downloading the next
  // season silently dropped the previous one; keeping separate batches also preserves
  // each batch's own "already merged" baseline.
  const existingIndex = batches.findIndex(
    (b) =>
      b.title === title &&
      (b.userId || undefined) === (userId || undefined) &&
      b.taskIds.some((id) => taskIds.includes(id))
  );
  const previous = existingIndex >= 0 ? batches[existingIndex] : undefined;
  const batch: AutoMergeBatch = {
    id: previous
      ? previous.id
      : `batch_${Date.now()}_${Math.random().toString(36).slice(2, 7)}`,
    userId,
    title,
    // Union instead of overwrite: downloading the same title again (e.g. the next
    // season) used to replace the pending batch's taskIds, so the earlier episodes
    // were silently never merged because their batch id had already been claimed.
    taskIds: previous ? Array.from(new Set([...previous.taskIds, ...taskIds])) : taskIds,
    outputName: outputName || previous?.outputName,
    // Keep the original timestamp so the 3-day expiry window is not extended forever.
    createdAt: previous ? previous.createdAt : Date.now(),
  };
  if (existingIndex >= 0) {
    batches[existingIndex] = batch;
  } else {
    batches.push(batch);
  }
  localStorage.setItem(STORAGE_KEY, JSON.stringify(batches));
}

export function removeAutoMergeBatch(batchId: string) {
  const batches = getAutoMergeBatches().filter((b) => b.id !== batchId);
  localStorage.setItem(STORAGE_KEY, JSON.stringify(batches));
}

export function replaceTaskIdInBatches(oldTaskId: string, newTaskId: string) {
  const batches = getAutoMergeBatches();
  let changed = false;
  for (const b of batches) {
    const idx = b.taskIds.indexOf(oldTaskId);
    if (idx !== -1) {
      b.taskIds[idx] = newTaskId;
      changed = true;
    }
  }
  if (changed) {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(batches));
  }
}

// Serializes runs: App and DownloadsPage both call this, and each run does a
// read-modify-write cycle on the persisted queue that must not interleave.
let processingQueue: Promise<void> = Promise.resolve();

export function processAutoMergeBatches(
  allTasks: DownloadTask[],
  onTriggered?: (title: string) => void,
  onError?: (msg: string) => void,
  currentUserId?: string
): Promise<void> {
  const run = processingQueue
    .then(() => runAutoMergeBatches(allTasks, onTriggered, onError, currentUserId))
    .catch(() => undefined);
  processingQueue = run;
  return run;
}

async function runAutoMergeBatches(
  allTasks: DownloadTask[],
  onTriggered?: (title: string) => void,
  onError?: (msg: string) => void,
  currentUserId?: string
) {
  const batches = getAutoMergeBatches();
  if (batches.length === 0) return;

  const taskMap = new Map<string, DownloadTask>();
  for (const t of allTasks) {
    taskMap.set(t.id, t);
  }

  const original = new Map(batches.map(batch => [batch.id, JSON.stringify(batch)]));
  const remaining: AutoMergeBatch[] = [];

  for (const batch of batches) {
    // Discard batches older than 3 days
    if (Date.now() - batch.createdAt > MAX_BATCH_AGE_MS) {
      continue;
    }

    // Multi-user isolation: If this batch belongs to another user, leave it untouched
    if (batch.userId && batch.userId !== currentUserId) {
      remaining.push(batch);
      continue;
    }

    const tasks = batch.taskIds.map((id) => taskMap.get(id));
    const existingTasks = tasks.filter((t): t is DownloadTask => Boolean(t));

    // If fewer than 2 tasks exist in database now, cannot merge
    if (existingTasks.length < 2) {
      continue;
    }

    // Prune deleted tasks from batch to prevent indefinite stalling
    if (existingTasks.length < batch.taskIds.length) {
      batch.taskIds = existingTasks.map((t) => t.id);
    }

    // Check if any failed
    const hasFailed = existingTasks.some((t) => t.status === 'failed');
    if (hasFailed) {
      // Keep in queue so retry can resume auto-merge
      remaining.push(batch);
      continue;
    }

    // Check if all tasks in batch are completed
    const allCompleted =
      existingTasks.length === batch.taskIds.length &&
      existingTasks.every((t) => t.status === 'completed');

    if (allCompleted) {
      // Server-side baseline: Find earliest createdAt among tasks in this batch
      // (both existingTasks and merge tasks share the server's SQLite clock, immune to client clock skew)
      const validTaskTimes = existingTasks
        .map((t) => new Date(t.createdAt).getTime())
        .filter((tm) => !isNaN(tm) && tm > 0);
      const serverBaselineTime = validTaskTimes.length > 0 ? Math.min(...validTaskTimes) : 0;

      // Check if backend already initiated or completed a merge task for this series
      const isAlreadyMergedOrMerging = allTasks.some(
        (t) =>
          (!batch.userId || !t.userId || t.userId === batch.userId) &&
          t.title === batch.title &&
          (t.status === 'merging' || t.status === 'completed') &&
          (t.episode.includes('合并') || t.sourceName === '本地合并') &&
          (serverBaselineTime > 0
            ? new Date(t.createdAt).getTime() >= serverBaselineTime - 60000
            : new Date(t.createdAt).getTime() >= batch.createdAt - 300000)
      );

      if (isAlreadyMergedOrMerging) {
        // Already merged or merging in backend; drop from queue without showing a duplicate toast
      } else if (!inFlightBatches.has(batch.id)) {
        inFlightBatches.add(batch.id);
        try {
          await api.mergeEpisodes(batch.title, batch.taskIds, batch.outputName);
          onTriggered?.(batch.title);
        } catch (err) {
          const errMsg = getErrorMessage(err) || String(err);
          if (
            errMsg.includes('正在准备中') ||
            errMsg.includes('请勿重复触发') ||
            errMsg.includes('已在进行中') ||
            errMsg.includes('already in progress')
          ) {
            // Backend autonomous merge already claimed and is preparing/executing this batch
            console.log(`[AutoMerge] Backend already claimed and preparing merge for "${batch.title}": ${errMsg}`);
          } else {
            console.error(`[AutoMerge] Failed to trigger auto-merge for "${batch.title}":`, err);
            onError?.(errMsg);
            // Keep in queue on transient network or server error so it can retry later
            remaining.push(batch);
          }
        } finally {
          inFlightBatches.delete(batch.id);
        }
      } else {
        // Merge request for this batch is already in-flight from another component
        remaining.push(batch);
      }
    } else {
      remaining.push(batch);
    }
  }

  const pending = new Map(remaining.map(batch => [batch.id, batch]));
  const next = getAutoMergeBatches().flatMap(batch => {
    if (original.get(batch.id) !== JSON.stringify(batch)) return [batch];
    const updated = pending.get(batch.id);
    return updated ? [updated] : [];
  });
  localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
}
