import { useEffect, useRef, useState } from 'react';
import { useToast } from '../components/Toast';
import { api } from '../services/api';
import type { DownloadTask, TaskStatus } from '../types';
import { processAutoMergeBatches } from '../utils/autoMerge';

function isActive(status: TaskStatus) {
  return status === 'downloading' || status === 'merging';
}

export function useDownloadActivity(userId: string | undefined, openDownloads: () => void) {
  const [count, setCount] = useState(0);
  const [snapshot, setSnapshot] = useState<{ userId: string; tasks: DownloadTask[] }>();
  const { success, error } = useToast();
  const openRef = useRef(openDownloads);
  openRef.current = openDownloads;

  useEffect(() => {
    setCount(0);
    setSnapshot(undefined);
    if (!userId) return;
    let disposed = false;
    let request = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let active = new Set<string>();
    let changes: Map<string, TaskStatus> | undefined;

    const notify = (title: string, body: string) => {
      if (!('Notification' in window) || Notification.permission !== 'granted') return;
      try {
        new Notification(title, { body }).onclick = () => {
          if (disposed) return;
          window.focus();
          openRef.current();
        };
      } catch (_) {}
    };

    const sync = async () => {
      const current = ++request;
      const updates = new Map<string, TaskStatus>();
      changes = updates;
      try {
        const tasks = await api.getDownloadTasks();
        if (disposed || current !== request) return;
        active = new Set(tasks.filter(task => isActive(task.status)).map(task => task.id));
        for (const [id, status] of updates) {
          if (isActive(status)) active.add(id);
          else active.delete(id);
        }
        setCount(active.size);
        const latest = tasks.map(task => {
          const status = updates.get(task.id);
          return status && status !== task.status ? { ...task, status } : task;
        });
        setSnapshot({ userId, tasks: latest });
        if (Array.from(updates.values()).includes('completed')) return;
        void processAutoMergeBatches(latest, title => {
          if (disposed) return;
          success(`《${title}》全集已下载完成，已自动启动全集合并！`);
          notify(`《${title}》已自动开始合并`, '所有分集下载就绪，正在后台拼接生成无缝单文件...');
        }, message => {
          if (!disposed) error(`自动合并失败: ${message}`);
        }, userId);
      } catch (_) {
        return;
      } finally {
        if (changes === updates) changes = undefined;
      }
    };

    const scheduleSync = () => {
      if (timer !== undefined) return;
      timer = setTimeout(() => {
        timer = undefined;
        void sync();
      }, 1000);
    };
    const unsubscribe = api.subscribeDownloadEvents(event => {
      if (disposed || (event.userId && event.userId !== userId)) return;
      const running = isActive(event.status);
      changes?.set(event.taskId, event.status);
      if (running) active.add(event.taskId);
      else active.delete(event.taskId);
      setCount(active.size);
      if (!running) scheduleSync();
      if (event.status === 'completed') {
        notify(`《${event.title}》已下载完成`, `${event.episode} 已准备就绪，点击进入下载中心查看`);
      }
    });
    void sync();
    window.addEventListener('zy_sse_reconnected', scheduleSync);
    return () => {
      disposed = true;
      clearTimeout(timer);
      window.removeEventListener('zy_sse_reconnected', scheduleSync);
      unsubscribe();
    };
  }, [userId, success, error]);

  return { count, tasks: snapshot?.userId === userId ? snapshot?.tasks : undefined };
}
