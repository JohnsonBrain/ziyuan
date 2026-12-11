import { useEffect, useRef } from 'react';
import { formatTime } from '../../utils/format';

export interface PlayerMenusSnapshot {
  showHelpModal: boolean;
  showLevelMenu: boolean;
  showAudioMenu: boolean;
  showSubtitleMenu: boolean;
  showEpisodeDrawer: boolean;
  isScreenLocked: boolean;
  nextEpCountdown: number | null;
  currentSubtitle: number;
  availableSubtitles: { id: number; name: string; lang?: string }[];
  customSubtitleName: string | null;
}

export interface PlayerShortcutHandlers {
  adjustPlaybackRate: (delta: number) => void;
  cancelNextEpCountdown: () => void;
  cycleAspectRatio: () => void;
  cycleAudioGain: () => void;
  handleCaptureSnapshot: () => void;
  handleFullscreen: () => void;
  handleNextEp: () => void;
  handleSkipIntro: () => void;
  handleSubtitleChange: (trackId: number) => void;
  handleTogglePiP: () => void;
  proceedToNextEpisodeImmediately: () => void;
  toggleAutoPlayNext: () => void;
  toggleMaximized: () => void;
}

export interface UsePlayerKeyboardShortcutsOptions {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  menusRef: React.MutableRefObject<PlayerMenusSnapshot>;
  longPressTimerRef: React.MutableRefObject<ReturnType<typeof setTimeout> | null>;
  prevRateBeforeLongPressRef: React.MutableRefObject<number>;
  isLongPressingSpeed: boolean;
  setIsLongPressingSpeed: React.Dispatch<React.SetStateAction<boolean>>;
  onClose: () => void;
  info: (message: string) => void;
  setShowHelpModal: React.Dispatch<React.SetStateAction<boolean>>;
  setShowEpisodeDrawer: React.Dispatch<React.SetStateAction<boolean>>;
  setIsScreenLocked: React.Dispatch<React.SetStateAction<boolean>>;
  setShowLevelMenu: React.Dispatch<React.SetStateAction<boolean>>;
  setShowAudioMenu: React.Dispatch<React.SetStateAction<boolean>>;
  setShowSubtitleMenu: React.Dispatch<React.SetStateAction<boolean>>;
  setVolume: React.Dispatch<React.SetStateAction<number>>;
  setMuted: React.Dispatch<React.SetStateAction<boolean>>;
  handlers: PlayerShortcutHandlers;
}

/**
 * Global keyboard/mouse shortcuts for the player. Handlers are read through a latest-ref
 * so the window listeners only re-register when lock/long-press state or close changes.
 */
export function usePlayerKeyboardShortcuts(options: UsePlayerKeyboardShortcutsOptions): void {
  const {
    videoRef,
    menusRef,
    longPressTimerRef,
    prevRateBeforeLongPressRef,
    isLongPressingSpeed,
    setIsLongPressingSpeed,
    onClose,
    info,
    setShowHelpModal,
    setShowEpisodeDrawer,
    setIsScreenLocked,
    setShowLevelMenu,
    setShowAudioMenu,
    setShowSubtitleMenu,
    setVolume,
    setMuted,
    handlers,
  } = options;

  const handlersRef = useRef(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      // Don't intercept if user is typing in an input/textarea
      const target = e.target as HTMLElement;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) {
        return;
      }

      const video = videoRef.current;
      if (!video) return;

      if (menusRef.current.isScreenLocked && e.code !== 'Escape') {
        return;
      }

      if (e.key === '?') {
        e.preventDefault();
        setShowHelpModal((prev) => !prev);
        return;
      }

      switch (e.code) {
        case 'Space':
          e.preventDefault();
          if (e.repeat) {
            // Holding Space: boost playback speed to 2.0x!
            if (!isLongPressingSpeed && videoRef.current) {
              prevRateBeforeLongPressRef.current = videoRef.current.playbackRate || 1.0;
              videoRef.current.playbackRate = 2.0;
              setIsLongPressingSpeed(true);
            }
            return;
          }
          if (isLongPressingSpeed) {
            return;
          }
          if (video.paused) {
            video.play().catch(() => {});
          } else {
            video.pause();
          }
          break;

        case 'ArrowLeft':
          e.preventDefault();
          video.currentTime = Math.max(0, video.currentTime - 5);
          info(`快退: ${formatTime(video.currentTime)}`);
          break;

        case 'ArrowRight':
          e.preventDefault();
          if (e.shiftKey) {
            handlersRef.current.handleSkipIntro();
          } else {
            video.currentTime = Math.min(video.duration || 999999, video.currentTime + 5);
            info(`快进: ${formatTime(video.currentTime)}`);
          }
          break;

        case 'KeyP':
          e.preventDefault();
          handlersRef.current.handleTogglePiP();
          break;

        case 'ArrowUp': {
          e.preventDefault();
          const nextUp = Math.min(1.0, Number((video.volume + 0.1).toFixed(2)));
          video.volume = nextUp;
          video.muted = false;
          setVolume(nextUp);
          setMuted(false);
          try {
            localStorage.setItem('zy_player_volume', String(nextUp));
            localStorage.setItem('zy_player_muted', 'false');
          } catch (_) {}
          info(`音量: ${Math.round(nextUp * 100)}%`);
          break;
        }

        case 'ArrowDown': {
          e.preventDefault();
          const nextDown = Math.max(0, Number((video.volume - 0.1).toFixed(2)));
          video.volume = nextDown;
          setVolume(nextDown);
          try {
            localStorage.setItem('zy_player_volume', String(nextDown));
          } catch (_) {}
          info(`音量: ${Math.round(nextDown * 100)}%`);
          break;
        }

        case 'KeyF':
          e.preventDefault();
          handlersRef.current.handleFullscreen();
          break;

        case 'KeyM':
          e.preventDefault();
          video.muted = !video.muted;
          setMuted(video.muted);
          try {
            localStorage.setItem('zy_player_muted', String(video.muted));
          } catch (_) {}
          info(video.muted ? '已静音' : '已取消静音');
          break;

        case 'KeyC':
          e.preventDefault();
          if (menusRef.current.currentSubtitle !== -1) {
            handlersRef.current.handleSubtitleChange(-1);
            info('字幕已关闭 (快捷键: C)');
          } else if (menusRef.current.availableSubtitles.length > 0) {
            handlersRef.current.handleSubtitleChange(0);
            info(`字幕已开启: ${menusRef.current.availableSubtitles[0].name} (快捷键: C)`);
          } else if (menusRef.current.customSubtitleName) {
            handlersRef.current.handleSubtitleChange(-2);
            info(`已开启外挂字幕: ${menusRef.current.customSubtitleName} (快捷键: C)`);
          } else {
            info('当前无可用字幕轨，可点击右下角按钮导入本地字幕');
          }
          break;

        case 'KeyR':
          e.preventDefault();
          handlersRef.current.cycleAspectRatio();
          break;

        case 'KeyB':
          e.preventDefault();
          handlersRef.current.cycleAudioGain();
          break;

        case 'BracketLeft':
          e.preventDefault();
          handlersRef.current.adjustPlaybackRate(-0.1);
          break;

        case 'BracketRight':
          e.preventDefault();
          handlersRef.current.adjustPlaybackRate(0.1);
          break;

        case 'Slash':
          if (e.shiftKey) {
            e.preventDefault();
            setShowHelpModal((prev) => !prev);
          }
          break;

        case 'KeyH':
          e.preventDefault();
          setShowHelpModal((prev) => !prev);
          break;

        case 'KeyT':
          e.preventDefault();
          handlersRef.current.toggleMaximized();
          break;

        case 'KeyA':
          e.preventDefault();
          handlersRef.current.toggleAutoPlayNext();
          break;

        case 'KeyN':
          e.preventDefault();
          handlersRef.current.handleNextEp();
          break;

        case 'KeyS':
          e.preventDefault();
          handlersRef.current.handleCaptureSnapshot();
          break;

        case 'KeyE':
          e.preventDefault();
          setShowEpisodeDrawer((prev) => {
            const next = !prev;
            info(next ? '已开启选集列表' : '已关闭选集列表');
            return next;
          });
          break;

        case 'Enter':
          if (menusRef.current.nextEpCountdown !== null) {
            e.preventDefault();
            handlersRef.current.proceedToNextEpisodeImmediately();
          }
          break;

        case 'Escape':
          e.preventDefault();
          if (menusRef.current.isScreenLocked) {
            setIsScreenLocked(false);
            info('已退出屏幕锁定');
          } else if (menusRef.current.showEpisodeDrawer) {
            setShowEpisodeDrawer(false);
          } else if (menusRef.current.nextEpCountdown !== null) {
            handlersRef.current.cancelNextEpCountdown();
          } else if (menusRef.current.showHelpModal) {
            setShowHelpModal(false);
          } else if (menusRef.current.showLevelMenu) {
            setShowLevelMenu(false);
          } else if (menusRef.current.showAudioMenu) {
            setShowAudioMenu(false);
          } else if (menusRef.current.showSubtitleMenu) {
            setShowSubtitleMenu(false);
          } else {
            onClose();
          }
          break;
      }
    };

    const handleKeyUp = (e: KeyboardEvent) => {
      if (e.code === 'Space') {
        if (isLongPressingSpeed && videoRef.current) {
          videoRef.current.playbackRate = prevRateBeforeLongPressRef.current;
          setIsLongPressingSpeed(false);
        }
      }
    };

    const handleGlobalMouseUp = () => {
      if (longPressTimerRef.current) {
        clearTimeout(longPressTimerRef.current);
        longPressTimerRef.current = null;
      }
      if (isLongPressingSpeed) {
        if (videoRef.current) {
          videoRef.current.playbackRate = prevRateBeforeLongPressRef.current;
        }
        setIsLongPressingSpeed(false);
      }
    };

    const handleWindowBlur = () => {
      handleGlobalMouseUp();
    };

    window.addEventListener('keydown', handleKeyDown);
    window.addEventListener('keyup', handleKeyUp);
    window.addEventListener('mouseup', handleGlobalMouseUp);
    window.addEventListener('blur', handleWindowBlur);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener('keyup', handleKeyUp);
      window.removeEventListener('mouseup', handleGlobalMouseUp);
      window.removeEventListener('blur', handleWindowBlur);
    };
    // Shortcut handlers are read through handlersRef so the listener only needs to
    // re-register when lock/long-press state or close callback changes.
  }, [
    videoRef,
    menusRef,
    longPressTimerRef,
    prevRateBeforeLongPressRef,
    isLongPressingSpeed,
    setIsLongPressingSpeed,
    onClose,
    info,
    setShowHelpModal,
    setShowEpisodeDrawer,
    setIsScreenLocked,
    setShowLevelMenu,
    setShowAudioMenu,
    setShowSubtitleMenu,
    setVolume,
    setMuted,
  ]);
}
