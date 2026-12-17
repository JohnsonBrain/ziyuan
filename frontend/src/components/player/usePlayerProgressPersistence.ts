import { useLayoutEffect, useRef } from 'react';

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
    const video = videoRef.current;
    if (!video || video.currentTime <= 5) return;
    const position = video.currentTime;
    try {
      localStorage.setItem(progressKey, String(position));
      localStorage.setItem(titleProgressKey, String(position));
    } catch (_) {}
    syncWatchHistoryToCloud(position, video.duration || 0, isBeacon);
  };

  const latestSaveRef = useRef(flushSaveTime);
  latestSaveRef.current = flushSaveTime;

  useLayoutEffect(() => {
    // Snapshot keys and sync callback per episode: the cleanup that runs when the
    // episode changes must persist the OLD episode's position under its own key,
    // not under the key of the episode that just started.
    const saveSnapshot = latestSaveRef.current;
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
