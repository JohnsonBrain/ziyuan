import { useEffect } from 'react';
import type { DownloadTask } from '../types';
import { formatSpeed } from '../utils/format';

const BASE_TITLE = '影视资源聚合';
const IDLE_TITLE = '下载管理中心 - 影视资源聚合';

/** Reflect live download speed and active task count in the browser tab title. */
export function useDownloadTabTitle(tasks: DownloadTask[]): void {
  useEffect(() => {
    const activeTasks = tasks.filter(
      (t) => t.status === 'downloading' || t.status === 'merging'
    );
    const activeCount = activeTasks.length;
    const totalSpeed = activeTasks.reduce((acc, t) => acc + (t.speedBytesSec || 0), 0);

    if (activeCount > 0) {
      document.title = `[${formatSpeed(totalSpeed)}] 下载中 (${activeCount}) - ${BASE_TITLE}`;
    } else {
      document.title = IDLE_TITLE;
    }

    return () => {
      document.title = BASE_TITLE;
    };
  }, [tasks]);
}
