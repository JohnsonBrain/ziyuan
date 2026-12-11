import { useEffect, useRef } from 'react';

export interface UsePlayerProgressPersistenceOptions {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  progressKey: string;
  titleProgressKey: string;
  syncWatchHistoryToCloud: (currentTime: number, duration: number, isBeacon?: boolean) => void;
}

/**
 * Persists playback progress when the tab unloads/backgrounds and when the episode
 * changes. Returns flushSaveTime for explicit pauses (always the current episode).
 */
export function usePlayerProgressPersistence(
  options: UsePlayerProgressPersistenceOptions
): { flushSaveTime: (isBeacon?: boolean) => void } {
  const { videoRef, progressKey, titleProgressKey, syncWatchHistoryToCloud } = options;

  const flushSaveTime = (isBeacon = false) => {
    if (videoRef.current && videoRef.current.currentTime > 5) {
      const cur = videoRef.current.currentTime;
      const dur = videoRef.current.duration || 0;
      try {
        localStorage.setItem(progressKey, String(cur));
        localStorage.setItem(titleProgressKey, String(cur));
      } catch (_) {}
      syncWatchHistoryToCloud(cur, dur, isBeacon);
    }
  };

  const latestSyncRef = useRef(syncWatchHistoryToCloud);
  latestSyncRef.current = syncWatchHistoryToCloud;

  useEffect(() => {
    // Snapshot keys and sync callback per episode: the cleanup that runs when the
    // episode changes must persist the OLD episode's position under its own key,
    // not under the key of the episode that just started.
    const sync = latestSyncRef.current;
    const saveSnapshot = (isBeacon: boolean) => {
      const video = videoRef.current;
      if (!video || video.currentTime <= 5) return;
      const cur = video.currentTime;
      const dur = video.duration || 0;
      try {
        localStorage.setItem(progressKey, String(cur));
        localStorage.setItem(titleProgressKey, String(cur));
      } catch (_) {}
      sync(cur, dur, isBeacon);
    };
    const handleUnload = () => {
      saveSnapshot(true);
    };
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        saveSnapshot(true);
      }
    };
    window.addEventListener('beforeunload', handleUnload);
    window.addEventListener('pagehide', handleUnload);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      window.removeEventListener('beforeunload', handleUnload);
      window.removeEventListener('pagehide', handleUnload);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      handleUnload();
    };
  }, [videoRef, progressKey, titleProgressKey]);

  return { flushSaveTime };
}
