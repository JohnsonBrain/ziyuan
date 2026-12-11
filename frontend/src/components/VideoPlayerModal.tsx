import {
  getErrorMessage } from '../utils/error';
import React,
  { useEffect,
  useRef,
  useState,
  useMemo } from 'react';
import Hls from 'hls.js';
import {
  X,
  Play,
  AlertCircle,
  RefreshCw,
  Layers,
  SkipForward,
  SkipBack,
  Gauge,
  Maximize2,
  PictureInPicture2,
  FastForward,
  Rewind,
  Volume2,
  VolumeX,
  Volume1,
  Pause,
  Tv,
  HelpCircle,
  Sliders,
  Languages,
  Subtitles,
  Camera,
  ArrowUpDown,
  Lock,
  Unlock,
  Zap,
  Sun,
  Radio,
  Loader2,
  Check,
} from 'lucide-react';
import { VideoDetail, Episode, AggregatedSource } from '../types';
import { useToast } from './Toast';
import { deduplicateSources } from '../utils/source';
import { formatTime } from '../utils/format';
import { parseEpisodeNum } from '../utils/episode';
import { api } from '../services/api';
import { PlayerHeader } from './player/PlayerHeader';
import { EpisodeDrawer } from './player/EpisodeDrawer';
import { PlayerShortcutsModal } from './player/PlayerShortcutsModal';

interface VideoPlayerModalProps {
  detail: VideoDetail;
  initialEpisode?: Episode;
  allSources?: AggregatedSource[];
  onSwitchSource?: (source: AggregatedSource) => Promise<void>;
  onClose: () => void;
  onDownloadEpisodes?: (episodes: Episode[]) => void;
}

const PLAYBACK_RATES = [0.75, 1.0, 1.25, 1.5, 2.0];

type AspectRatioMode = 'auto' | 'fill' | 'cover' | '4:3';

const ASPECT_RATIO_OPTIONS: { id: AspectRatioMode; label: string; title: string; videoClass: string }[] = [
  { id: 'auto', label: '默认', title: '原始保持 (含黑边)', videoClass: 'w-full h-full object-contain' },
  { id: 'fill', label: '铺满', title: '全屏拉伸铺满 (无黑边)', videoClass: 'w-full h-full object-fill' },
  { id: 'cover', label: '裁剪', title: '等比缩放裁切铺满', videoClass: 'w-full h-full object-cover' },
  { id: '4:3', label: '4:3', title: '强制 4:3 比例显示', videoClass: 'h-full aspect-[4/3] object-contain mx-auto' },
];

export const VideoPlayerModal: React.FC<VideoPlayerModalProps> = ({
  detail,
  initialEpisode,
  allSources,
  onSwitchSource,
  onClose,
  onDownloadEpisodes,
}) => {
  const { info, success, error: toastError } = useToast();
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const hlsRef = useRef<Hls | null>(null);
  const applySavedTimeRef = useRef<(() => void) | null>(null);

  // Screen Lock mode (especially on mobile/fullscreen to prevent accidental touches & gestures)
  const [isScreenLocked, setIsScreenLocked] = useState<boolean>(false);

  // Screen Brightness state (0.3 ~ 1.8, 1.0 = normal)
  const [brightness, setBrightness] = useState<number>(() => {
    try {
      const saved = localStorage.getItem('zy_player_brightness');
      if (saved !== null) {
        const parsed = parseFloat(saved);
        if (!isNaN(parsed) && parsed >= 0.3 && parsed <= 1.8) return parsed;
      }
    } catch (_) {}
    return 1.0;
  });
  const brightnessRef = useRef<number>(brightness);
  brightnessRef.current = brightness;

  const [hudInfo, setHudInfo] = useState<{
    text: string;
    icon: 'seek-fwd' | 'seek-bwd' | 'volume' | 'mute' | 'play' | 'pause' | 'brightness' | 'speed';
  } | null>(null);
  const hudTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const showHud = (
    text: string,
    icon: 'seek-fwd' | 'seek-bwd' | 'volume' | 'mute' | 'play' | 'pause' | 'brightness' | 'speed',
    duration = 1000
  ) => {
    if (hudTimerRef.current) clearTimeout(hudTimerRef.current);
    setHudInfo({ text, icon });
    hudTimerRef.current = setTimeout(() => {
      setHudInfo(null);
    }, duration);
  };

  // Double-tap / double-click seek animation ripple state
  const [seekRipple, setSeekRipple] = useState<'left' | 'right' | null>(null);
  const seekRippleTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const triggerSeekRipple = (side: 'left' | 'right') => {
    if (seekRippleTimerRef.current) clearTimeout(seekRippleTimerRef.current);
    setSeekRipple(side);
    seekRippleTimerRef.current = setTimeout(() => {
      setSeekRipple(null);
    }, 650);
  };

  // Touch gesture state
  const touchStateRef = useRef<{
    startX: number;
    startY: number;
    startVideoTime: number;
    startVolume: number;
    startBrightness: number;
    mode: 'none' | 'seeking' | 'volume' | 'brightness';
    targetSeekTime: number;
  }>({
    startX: 0,
    startY: 0,
    startVideoTime: 0,
    startVolume: 1,
    startBrightness: 1,
    mode: 'none',
    targetSeekTime: 0,
  });

  const lastTapRef = useRef<{ time: number; x: number; y: number } | null>(null);

  // Long press for 2.0x playback speed gesture
  const [isLongPressingSpeed, setIsLongPressingSpeed] = useState(false);
  const prevRateBeforeLongPressRef = useRef<number>(1.0);
  const longPressTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const handleTouchStart = (e: React.TouchEvent<HTMLDivElement>) => {
    if (isScreenLocked) return;
    if (e.touches.length !== 1) return;
    const touch = e.touches[0];
    const container = containerRef.current;
    if (!container) return;
    const rect = container.getBoundingClientRect();

    // If touching near top header or bottom controls bar, let header/controls handle it
    if (touch.clientY < rect.top + 54 || touch.clientY > rect.bottom - 64) {
      return;
    }

    const video = videoRef.current;
    if (!video) return;

    if (!video.paused) {
      if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
      longPressTimerRef.current = setTimeout(() => {
        if (touchStateRef.current.mode === 'none' && video && !video.paused) {
          prevRateBeforeLongPressRef.current = video.playbackRate || 1.0;
          video.playbackRate = 2.0;
          setIsLongPressingSpeed(true);
        }
      }, 450);
    }

    const now = Date.now();
    const lastTap = lastTapRef.current;
    const relX = (touch.clientX - rect.left) / rect.width;

    // Double-tap detection (< 320ms and within 40px)
    if (
      lastTap &&
      now - lastTap.time < 320 &&
      Math.hypot(touch.clientX - lastTap.x, touch.clientY - lastTap.y) < 40
    ) {
      if (longPressTimerRef.current) {
        if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
        longPressTimerRef.current = null;
      }
      lastTapRef.current = null;
      if (relX < 0.35) {
        // Double tap left: Seek backward 10s
        const newT = Math.max(0, video.currentTime - 10);
        video.currentTime = newT;
        triggerSeekRipple('left');
        showHud(`快退 10 秒 (${formatTime(newT)})`, 'seek-bwd');
      } else if (relX > 0.65) {
        // Double tap right: Seek forward 10s
        const newT = Math.min(video.duration || 999999, video.currentTime + 10);
        video.currentTime = newT;
        triggerSeekRipple('right');
        showHud(`快进 10 秒 (${formatTime(newT)})`, 'seek-fwd');
      } else {
        // Double tap center: Toggle play/pause
        if (video.paused) {
          video.play().catch(() => {});
          showHud('播放', 'play');
        } else {
          video.pause();
          showHud('暂停', 'pause');
        }
      }
      touchStateRef.current.mode = 'none';
      return;
    }

    lastTapRef.current = { time: now, x: touch.clientX, y: touch.clientY };

    touchStateRef.current = {
      startX: touch.clientX,
      startY: touch.clientY,
      startVideoTime: video.currentTime,
      startVolume: video.volume,
      startBrightness: brightnessRef.current,
      mode: 'none',
      targetSeekTime: video.currentTime,
    };
  };

  const handleTouchMove = (e: React.TouchEvent<HTMLDivElement>) => {
    if (isScreenLocked) return;
    if (e.touches.length !== 1) return;
    const touch = e.touches[0];
    const container = containerRef.current;
    const video = videoRef.current;
    if (!container || !video) return;

    const state = touchStateRef.current;
    const deltaX = touch.clientX - state.startX;
    const deltaY = touch.clientY - state.startY;
    const rect = container.getBoundingClientRect();

    if (Math.abs(deltaX) > 10 || Math.abs(deltaY) > 10) {
      if (longPressTimerRef.current) {
        if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
        longPressTimerRef.current = null;
      }
    }

    if (state.mode === 'none') {
      const DEADZONE = 18;
      if (Math.abs(deltaX) > DEADZONE && Math.abs(deltaX) > Math.abs(deltaY) * 1.3) {
        state.mode = 'seeking';
        state.startX = touch.clientX;
        return;
      } else if (Math.abs(deltaY) > DEADZONE && Math.abs(deltaY) > Math.abs(deltaX) * 1.3) {
        const startRelX = (state.startX - rect.left) / rect.width;
        if (startRelX > 0.55) {
          // Touch on right 45% controls volume
          state.mode = 'volume';
          state.startY = touch.clientY;
          return;
        } else if (startRelX < 0.45) {
          // Touch on left 45% controls brightness
          state.mode = 'brightness';
          state.startY = touch.clientY;
          return;
        }
      }
    }

    if (state.mode === 'seeking') {
      const seekDeltaSec = (deltaX / rect.width) * 90;
      const startT = Number.isFinite(state.startVideoTime) ? state.startVideoTime : (video.currentTime || 0);
      const dur = Number.isFinite(video.duration) && video.duration > 0 ? video.duration : 999999;
      const targetTime = Math.max(0, Math.min(dur, startT + seekDeltaSec));
      state.targetSeekTime = Number.isFinite(targetTime) ? targetTime : 0;
      const sign = seekDeltaSec >= 0 ? '+' : '';
      showHud(
        `${formatTime(state.targetSeekTime)} (${sign}${Math.round(seekDeltaSec)}s)`,
        seekDeltaSec >= 0 ? 'seek-fwd' : 'seek-bwd',
        1500
      );
    } else if (state.mode === 'volume') {
      const volDelta = -(deltaY / rect.height) * 1.3;
      const newVol = Math.max(0, Math.min(1, state.startVolume + volDelta));
      video.volume = newVol;
      video.muted = newVol === 0;
      setVolume(newVol);
      setMuted(newVol === 0);
      try {
        localStorage.setItem('zy_player_volume', String(newVol));
        localStorage.setItem('zy_player_muted', String(newVol === 0));
      } catch (_) {}
      showHud(`音量: ${Math.round(newVol * 100)}%`, newVol === 0 ? 'mute' : 'volume', 1200);
    } else if (state.mode === 'brightness') {
      const bDelta = -(deltaY / rect.height) * 1.5;
      const newB = Math.max(0.3, Math.min(1.8, Math.round((state.startBrightness + bDelta) * 100) / 100));
      setBrightness(newB);
      brightnessRef.current = newB;
      try {
        localStorage.setItem('zy_player_brightness', String(newB));
      } catch (_) {}
      showHud(`亮度: ${Math.round(newB * 100)}%`, 'brightness', 1200);
    }
  };

  const handleTouchEnd = () => {
    if (longPressTimerRef.current) {
      if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
      longPressTimerRef.current = null;
    }
    if (isLongPressingSpeed) {
      if (videoRef.current) {
        videoRef.current.playbackRate = prevRateBeforeLongPressRef.current;
      }
      setIsLongPressingSpeed(false);
    }
    if (isScreenLocked) return;
    const state = touchStateRef.current;
    const video = videoRef.current;
    if (state.mode === 'seeking' && video) {
      if (Number.isFinite(state.targetSeekTime) && state.targetSeekTime >= 0) {
        video.currentTime = state.targetSeekTime;
        showHud(`已跳转至 ${formatTime(state.targetSeekTime)}`, 'seek-fwd', 800);
      }
    }
    state.mode = 'none';
  };

  const handleMouseDown = (e: React.MouseEvent<HTMLDivElement>) => {
    if (isScreenLocked || e.button !== 0) return;
    const video = videoRef.current;
    if (!video || video.paused) return;
    if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
    longPressTimerRef.current = setTimeout(() => {
      if (video && !video.paused) {
        prevRateBeforeLongPressRef.current = video.playbackRate || 1.0;
        video.playbackRate = 2.0;
        setIsLongPressingSpeed(true);
      }
    }, 450);
  };

  const handleMouseUp = () => {
    if (longPressTimerRef.current) {
      if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
      longPressTimerRef.current = null;
    }
    if (isLongPressingSpeed) {
      if (videoRef.current) {
        videoRef.current.playbackRate = prevRateBeforeLongPressRef.current;
      }
      setIsLongPressingSpeed(false);
    }
  };

  const handleContainerDoubleClick = (e: React.MouseEvent<HTMLDivElement>) => {
    if (isScreenLocked) return;
    const target = e.target as HTMLElement;
    if (target.closest('button') || target.closest('input') || target.closest('select')) {
      return;
    }
    const container = containerRef.current;
    if (!container) return;
    const rect = container.getBoundingClientRect();
    if (e.clientY > rect.bottom - 50) return;

    const video = videoRef.current;
    if (!video) return;

    const relX = (e.clientX - rect.left) / rect.width;
    if (relX < 0.3) {
      // Double click left: Seek backward 10s
      const newT = Math.max(0, video.currentTime - 10);
      video.currentTime = newT;
      triggerSeekRipple('left');
      showHud(`快退 10 秒 (${formatTime(newT)})`, 'seek-bwd');
    } else if (relX > 0.7) {
      // Double click right: Seek forward 10s
      const newT = Math.min(video.duration || 999999, video.currentTime + 10);
      video.currentTime = newT;
      triggerSeekRipple('right');
      showHud(`快进 10 秒 (${formatTime(newT)})`, 'seek-fwd');
    } else {
      // Double click center: Toggle fullscreen
      handleFullscreen();
    }
  };

  const [currentPlaylistIdx, setCurrentPlaylistIdx] = useState(0);
  const activePlaylist = detail.playlists[currentPlaylistIdx] || detail.playlists[0];

  // Episode sorting order (asc / desc)
  const [episodeSortReversed, setEpisodeSortReversed] = useState<boolean>(() => {
    try {
      return localStorage.getItem('zy_player_ep_reversed') === 'true';
    } catch (_) {
      return false;
    }
  });

  const toggleEpisodeSort = () => {
    setEpisodeSortReversed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem('zy_player_ep_reversed', String(next));
      } catch (_) {}
      info(next ? '分集列表已切换为：倒序排列' : '分集列表已切换为：正序排列');
      return next;
    });
  };

  const displayedEpisodes = useMemo(() => {
    if (!activePlaylist?.episodes) return [];
    const indexed = activePlaylist.episodes.map((ep, originalIdx) => ({ ep, originalIdx }));
    return episodeSortReversed ? [...indexed].reverse() : indexed;
  }, [activePlaylist?.episodes, episodeSortReversed]);

  // Active chunk index for large episode lists (> 20 episodes). -1 means "All"
  const [activeEpisodeChunk, setActiveEpisodeChunk] = useState<number>(-1);

  // Generate 20-episode chunks for rapid navigation
  const episodeChunks = useMemo(() => {
    if (!activePlaylist?.episodes || activePlaylist.episodes.length <= 20) return [];
    const total = activePlaylist.episodes.length;
    const chunks: { label: string; start: number; end: number; chunkIdx: number }[] = [];
    for (let i = 0; i < total; i += 20) {
      const start = i + 1;
      const end = Math.min(i + 20, total);
      chunks.push({
        label: `${start}-${end}集`,
        start,
        end,
        chunkIdx: chunks.length,
      });
    }
    return chunks;
  }, [activePlaylist?.episodes]);

  // Quick search / filter for episodes in large playlists
  const [episodeSearch, setEpisodeSearch] = useState<string>('');
  const activeEpRef = useRef<HTMLButtonElement | null>(null);
  const drawerActiveEpRef = useRef<HTMLButtonElement | null>(null);

  const filteredEpisodes = useMemo(() => {
    const list = displayedEpisodes;
    if (episodeSearch.trim()) {
      const q = episodeSearch.trim().toLowerCase();
      return list.filter(({ ep }) => ep.name.toLowerCase().includes(q));
    }
    if (activeEpisodeChunk === -1 || episodeChunks.length === 0) {
      return list;
    }
    const chunk = episodeChunks[activeEpisodeChunk];
    if (!chunk) return list;
    return list.filter(({ originalIdx }) => {
      const epNum = originalIdx + 1;
      return epNum >= chunk.start && epNum <= chunk.end;
    });
  }, [displayedEpisodes, activeEpisodeChunk, episodeChunks, episodeSearch]);

  const [currentEpIdx, setCurrentEpIdx] = useState(() => {
    if (!initialEpisode || !activePlaylist?.episodes) return 0;
    const initialNum = parseEpisodeNum(initialEpisode.name);
    let found = activePlaylist.episodes.findIndex(
      (e) =>
        (initialEpisode.url && e.url === initialEpisode.url) ||
        (initialEpisode.name && e.name.trim() === initialEpisode.name.trim())
    );
    if (found === -1 && initialNum !== null) {
      found = activePlaylist.episodes.findIndex((e) => parseEpisodeNum(e.name) === initialNum);
    }
    return found !== -1 ? found : 0;
  });

  // When playing episode changes, ensure active episode is visible if chunks are used
  useEffect(() => {
    if (activeEpisodeChunk !== -1 && episodeChunks.length > 0) {
      const epNum = currentEpIdx + 1;
      const targetChunk = episodeChunks.find((c) => epNum >= c.start && epNum <= c.end);
      if (targetChunk && targetChunk.chunkIdx !== activeEpisodeChunk) {
        setActiveEpisodeChunk(targetChunk.chunkIdx);
      }
    }
  }, [currentEpIdx, episodeChunks, activeEpisodeChunk]);

  // Auto scroll to active episode in main grid
  useEffect(() => {
    if (activeEpRef.current) {
      activeEpRef.current.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'smooth' });
    }
  }, [currentEpIdx, activeEpisodeChunk]);

  const [switchingSource, setSwitchingSource] = useState(false);
  const [switchingSourceId, setSwitchingSourceId] = useState<string | null>(null);
  const pendingResumeTimeRef = useRef<number>(0);
  const pendingResumeEpNameRef = useRef<string | null>(null);

  // Jump to initial episode if provided or changes
  useEffect(() => {
    if (initialEpisode && activePlaylist?.episodes) {
      const initialNum = parseEpisodeNum(initialEpisode.name);
      let found = activePlaylist.episodes.findIndex(
        (e) =>
          (initialEpisode.url && e.url === initialEpisode.url) ||
          (initialEpisode.name && e.name.trim() === initialEpisode.name.trim())
      );
      if (found === -1 && initialNum !== null) {
        found = activePlaylist.episodes.findIndex((e) => parseEpisodeNum(e.name) === initialNum);
      }
      if (found !== -1) {
        setCurrentEpIdx(found);
      }
    }
  }, [initialEpisode, activePlaylist]);

  // Seamless episode matching across sources when user switches upstream source
  useEffect(() => {
    if (pendingResumeEpNameRef.current && activePlaylist?.episodes) {
      const targetName = pendingResumeEpNameRef.current;
      const targetNum = parseEpisodeNum(targetName);

      let matchedIdx = activePlaylist.episodes.findIndex((e) => e.name === targetName);
      if (matchedIdx === -1 && targetNum !== null) {
        matchedIdx = activePlaylist.episodes.findIndex((e) => parseEpisodeNum(e.name) === targetNum);
      }
      if (matchedIdx !== -1) {
        setCurrentEpIdx(matchedIdx);
      } else if (currentEpIdx >= activePlaylist.episodes.length) {
        setCurrentEpIdx(Math.max(0, activePlaylist.episodes.length - 1));
      }
      pendingResumeEpNameRef.current = null;
    }
  }, [detail, activePlaylist, currentEpIdx]);

  // Guard against out-of-bounds episode index when switching sources or playlists with varying episode counts
  useEffect(() => {
    if (activePlaylist?.episodes && activePlaylist.episodes.length > 0) {
      if (currentEpIdx >= activePlaylist.episodes.length) {
        setCurrentEpIdx(Math.max(0, activePlaylist.episodes.length - 1));
      }
    }
  }, [activePlaylist?.episodes, currentEpIdx]);

  // Clean deduplicated sources list
  const uniqueSources = useMemo(() => deduplicateSources(allSources), [allSources]);

  // Find lowest latency recommended source
  const bestLatencySourceId = useMemo(() => {
    if (!uniqueSources || uniqueSources.length <= 1) return null;
    let minLat = 999999;
    let bestId: string | null = null;
    for (const s of uniqueSources) {
      if (s.latencyMs && s.latencyMs > 0 && s.latencyMs < minLat) {
        minLat = s.latencyMs;
        bestId = s.sourceId;
      }
    }
    return bestId;
  }, [uniqueSources]);

  // Next candidate source for 1-click fallback when playback encounters fatal errors
  const nextAlternativeSource = React.useMemo(() => {
    if (!uniqueSources || uniqueSources.length <= 1) return null;
    const currentIdx = uniqueSources.findIndex(
      (s) =>
        (s.sourceId === detail.sourceId && String(s.vodId) === String(detail.vodId)) ||
        (s.sourceId === detail.sourceId && (!detail.vodId || !s.vodId)) ||
        (s.sourceName === detail.sourceName && String(s.vodId) === String(detail.vodId))
    );
    if (currentIdx === -1) return uniqueSources[0];
    return uniqueSources[(currentIdx + 1) % uniqueSources.length];
  }, [uniqueSources, detail.sourceId, detail.vodId, detail.sourceName]);

  // Buffer stall watchdog for auto self-healing prompt
  const [bufferStallWarning, setBufferStallWarning] = useState<boolean>(false);
  const stallTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const handleVideoWaiting = () => {
    if (stallTimerRef.current) clearTimeout(stallTimerRef.current);
    stallTimerRef.current = setTimeout(() => {
      if (videoRef.current && videoRef.current.readyState < 3 && nextAlternativeSource) {
        setBufferStallWarning(true);
      }
    }, 7000);
  };

  const clearStallWarning = () => {
    if (stallTimerRef.current) clearTimeout(stallTimerRef.current);
    setBufferStallWarning(false);
  };

  const currentEp = activePlaylist?.episodes?.[currentEpIdx] || activePlaylist?.episodes?.[0] || { name: '播放', url: '' };

  const isCrossOriginSafe = useMemo(() => {
    const url = currentEp?.url;
    if (!url) return false;
    return url.startsWith('/') || url.startsWith(window.location.origin);
  }, [currentEp?.url]);

  const [error, setError] = useState<string | null>(null);
  // Incremented by the "retry this source" action to force the stream-loading effect
  // to tear down and re-create the current player (same episode/playlist URL).
  const [streamReloadKey, setStreamReloadKey] = useState(0);
  const [playbackRate, setPlaybackRate] = useState<number>(() => {
    try {
      const saved = localStorage.getItem('zy_player_default_rate');
      if (saved !== null) {
        const parsed = parseFloat(saved);
        if (!isNaN(parsed) && parsed >= 0.5 && parsed <= 3.0) return parsed;
      }
    } catch (_) {}
    return 1.0;
  });
  const [, setResumedTime] = useState<number | null>(null);

  // Persistent volume and mute state
  const [volume, setVolume] = useState(() => {
    try {
      const saved = localStorage.getItem('zy_player_volume');
      if (saved !== null) {
        const parsed = parseFloat(saved);
        if (!isNaN(parsed) && parsed >= 0 && parsed <= 1) return parsed;
      }
    } catch (_) {}
    return 1.0;
  });

  const [muted, setMuted] = useState(() => {
    try {
      return localStorage.getItem('zy_player_muted') === 'true';
    } catch (_) {}
    return false;
  });

  // Persistent Aspect Ratio
  const [aspectRatio, setAspectRatio] = useState<AspectRatioMode>(() => {
    try {
      const saved = localStorage.getItem('zy_player_aspect_ratio');
      if (saved && ['auto', 'fill', 'cover', '4:3'].includes(saved)) {
        return saved as AspectRatioMode;
      }
    } catch (_) {}
    return 'auto';
  });

  const cycleAspectRatio = () => {
    setAspectRatio((prev) => {
      const order: AspectRatioMode[] = ['auto', 'fill', 'cover', '4:3'];
      const nextIdx = (order.indexOf(prev) + 1) % order.length;
      const nextMode = order[nextIdx];
      try {
        localStorage.setItem('zy_player_aspect_ratio', nextMode);
      } catch (_) {}
      const opt = ASPECT_RATIO_OPTIONS.find((o) => o.id === nextMode);
      info(`画面比例: ${opt?.label} (${opt?.title})`);
      return nextMode;
    });
  };

  interface VideoQualityLevel {
    id: number;
    label: string;
    height: number;
    bitrate: number;
  }
  const [availableLevels, setAvailableLevels] = useState<VideoQualityLevel[]>([]);
  const [currentLevel, setCurrentLevel] = useState<number>(-1);
  const [showLevelMenu, setShowLevelMenu] = useState(false);

  // Audio tracks state (for multi-lingual or dual-audio HLS streams)
  interface AudioTrack {
    id: number;
    name: string;
    lang?: string;
  }
  const [availableAudioTracks, setAvailableAudioTracks] = useState<AudioTrack[]>([]);
  const [currentAudioTrack, setCurrentAudioTrack] = useState<number>(0);
  const [showAudioMenu, setShowAudioMenu] = useState(false);

  // Subtitle tracks state (HLS embedded + external .vtt / .srt)
  interface SubtitleTrack {
    id: number;
    name: string;
    lang?: string;
  }
  const [availableSubtitles, setAvailableSubtitles] = useState<SubtitleTrack[]>([]);
  const [currentSubtitle, setCurrentSubtitle] = useState<number>(-1); // -1: off, >=0: HLS, -2: custom external
  const [showSubtitleMenu, setShowSubtitleMenu] = useState(false);
  const [customSubtitleUrl, setCustomSubtitleUrl] = useState<string | null>(null);
  const [customSubtitleName, setCustomSubtitleName] = useState<string | null>(null);
  const customSubtitleUrlRef = useRef<string | null>(null);
  const virtualM3u8UrlRef = useRef<string | null>(null);
  const subFileInputRef = useRef<HTMLInputElement | null>(null);

  // Subtitle timing offset in seconds (-2.0s ~ +2.0s)
  const [subtitleOffset, setSubtitleOffset] = useState<number>(() => {
    try {
      const saved = localStorage.getItem('zy_player_sub_offset');
      return saved ? parseFloat(saved) : 0;
    } catch (_) {
      return 0;
    }
  });
  const rawCustomVttRef = useRef<string>('');

  const shiftVttTimestamps = (vtt: string, offsetSec: number): string => {
    if (offsetSec === 0) return vtt;
    return vtt.replace(/(\d{2}:\d{2}:\d{2}\.\d{3})\s*-->\s*(\d{2}:\d{2}:\d{2}\.\d{3})/g, (_, start, end) => {
      const shiftTime = (t: string) => {
        const [h, m, rest] = t.split(':');
        const [s, ms] = rest.split('.');
        let total = parseInt(h, 10) * 3600 + parseInt(m, 10) * 60 + parseInt(s, 10) + parseInt(ms, 10) / 1000;
        total = Math.max(0, total + offsetSec);
        const newH = Math.floor(total / 3600);
        const newM = Math.floor((total % 3600) / 60);
        const newS = Math.floor(total % 60);
        const newMs = Math.round((total % 1) * 1000);
        return `${String(newH).padStart(2, '0')}:${String(newM).padStart(2, '0')}:${String(newS).padStart(2, '0')}.${String(newMs).padStart(3, '0')}`;
      };
      return `${shiftTime(start)} --> ${shiftTime(end)}`;
    });
  };

  const applySubtitleOffset = (nextOffset: number) => {
    const clamped = Math.round(nextOffset * 10) / 10;
    setSubtitleOffset(clamped);
    try {
      localStorage.setItem('zy_player_sub_offset', String(clamped));
    } catch (_) {}

    // Re-generate custom VTT blob if present
    if (rawCustomVttRef.current) {
      const shifted = shiftVttTimestamps(rawCustomVttRef.current, clamped);
      const blob = new Blob([shifted], { type: 'text/vtt;charset=utf-8' });
      if (customSubtitleUrlRef.current) {
        URL.revokeObjectURL(customSubtitleUrlRef.current);
      }
      const objUrl = URL.createObjectURL(blob);
      customSubtitleUrlRef.current = objUrl;
      setCustomSubtitleUrl(objUrl);
    }

    const msg = clamped > 0 ? `字幕提前: +${clamped.toFixed(1)}s` : clamped < 0 ? `字幕延后: ${clamped.toFixed(1)}s` : '字幕时间轴已重置 (0s)';
    info(msg);
  };

  // Configurable skip intro duration (30s / 60s / 90s / 120s)
  const [skipIntroSec, setSkipIntroSec] = useState<number>(() => {
    try {
      const saved = localStorage.getItem('zy_player_skip_intro_sec');
      if (saved) {
        const parsed = parseInt(saved, 10);
        if ([30, 60, 90, 120].includes(parsed)) return parsed;
      }
    } catch (_) {}
    return 90;
  });

  const cycleSkipIntroSec = () => {
    const nextSec = skipIntroSec === 30 ? 60 : skipIntroSec === 60 ? 90 : skipIntroSec === 90 ? 120 : 30;
    setSkipIntroSec(nextSec);
    try {
      localStorage.setItem('zy_player_skip_intro_sec', String(nextSec));
    } catch (_) {}
    info(`跳过片头时长已设为: +${nextSec} 秒`);
  };

  // Maximized / Theater Mode state (defaults to true for spacious maximized viewing)
  const [isMaximized, setIsMaximized] = useState<boolean>(() => {
    try {
      const saved = localStorage.getItem('zy_player_maximized');
      return saved === null ? true : saved === 'true';
    } catch (_) {
      return true;
    }
  });

  const toggleMaximized = () => {
    const next = !isMaximized;
    setIsMaximized(next);
    try {
      localStorage.setItem('zy_player_maximized', String(next));
    } catch (_) {}
    info(next ? '已开启最大化宽屏剧场模式' : '已恢复标准弹窗模式');
  };

  // Auto skip intro state
  const [autoSkipIntro, setAutoSkipIntro] = useState<boolean>(() => {
    try {
      return localStorage.getItem('zy_player_auto_skip_intro') === 'true';
    } catch (_) {
      return false;
    }
  });

  const toggleAutoSkipIntro = () => {
    const next = !autoSkipIntro;
    setAutoSkipIntro(next);
    try {
      localStorage.setItem('zy_player_auto_skip_intro', String(next));
    } catch (_) {}
    info(next ? `已开启自动跳过片头 (+${skipIntroSec}s)` : '已关闭自动跳过片头');
  };

  // Cloud watch history sync & Audio boost & Frame capture state
  const lastCloudSyncRef = useRef<number>(0);

  const syncWatchHistoryToCloud = (currentTime: number, duration: number, isBeacon = false) => {
    if (currentTime <= 5) return;
    const payload = {
      videoTitle: detail.vodName,
      episodeName: currentEp.name,
      sourceName: detail.sourceName,
      progressSeconds: currentTime,
      durationSeconds: duration,
      poster: detail.vodPic,
    };

    if (isBeacon && typeof fetch !== 'undefined') {
      try {
        const token = localStorage.getItem('zy_auth_token');
        const headers: Record<string, string> = { 'Content-Type': 'application/json' };
        if (token) headers['Authorization'] = `Bearer ${token}`;
        fetch('/api/history', {
          method: 'POST',
          headers,
          body: JSON.stringify(payload),
          keepalive: true,
        }).catch(() => {});
        return;
      } catch (_) {}
    }

    try {
      api.saveWatchHistory(payload).catch(() => {});
    } catch (_) {}
  };

  // Video Frame snapshot capture
  const handleCaptureSnapshot = async () => {
    if (!isCrossOriginSafe) {
      toastError('第三方外链视频受浏览器跨域安全限制，无法截图（已下载分集可正常截图）');
      return;
    }
    const video = videoRef.current;
    if (!video || !video.videoWidth || !video.videoHeight) {
      toastError('无法截取当前画面：视频尚未就绪');
      return;
    }
    try {
      const canvas = document.createElement('canvas');
      canvas.width = video.videoWidth;
      canvas.height = video.videoHeight;
      const ctx = canvas.getContext('2d');
      if (!ctx) {
        toastError('无法初始化 Canvas 绘图上下文');
        return;
      }
      ctx.drawImage(video, 0, 0, canvas.width, canvas.height);

      canvas.toBlob(async (blob) => {
        if (!blob) {
          toastError('生成截图图片失败');
          return;
        }

        let copied = false;
        if (navigator.clipboard && typeof ClipboardItem !== 'undefined') {
          try {
            await navigator.clipboard.write([
              new ClipboardItem({ 'image/png': blob })
            ]);
            copied = true;
          } catch (_) {}
        }

        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        const safeVod = (detail.vodName || '视频').replace(/[:*?"<>|\\/]/g, '_').trim();
        const safeEp = (currentEp?.name || '片段').replace(/[:*?"<>|\\/]/g, '_').trim();
        const safeTime = formatTime(video.currentTime).replace(/[:*?"<>|\\/]/g, '-').trim();
        const filename = `${safeVod}_${safeEp}_${safeTime}.png`;
        a.href = url;
        a.download = filename;
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        // Large 4K screenshots may still be streaming when a 1s timer fires.
        setTimeout(() => URL.revokeObjectURL(url), 60000);

        success(copied ? `已下载高清截图并复制到剪贴板！(${canvas.width}x${canvas.height})` : `已下载高清截图！(${canvas.width}x${canvas.height})`);
      }, 'image/png');
    } catch (err) {
      toastError(`截屏失败: ${getErrorMessage(err) || err}`);
    }
  };

  const handleAudioTrackChange = (trackId: number) => {
    if (!hlsRef.current) return;
    hlsRef.current.audioTrack = trackId;
    setCurrentAudioTrack(trackId);
    setShowAudioMenu(false);
    const track = availableAudioTracks.find((t) => t.id === trackId);
    info(`音轨已切换为: ${track?.name || `音轨 ${trackId + 1}`}`);
  };

  const handleSubtitleChange = (trackId: number) => {
    if (trackId === -2) {
      if (hlsRef.current) hlsRef.current.subtitleTrack = -1;
      setCurrentSubtitle(-2);
      setShowSubtitleMenu(false);
      info(`已启用外挂字幕: ${customSubtitleName || '本地字幕'}`);
      return;
    }
    if (hlsRef.current) {
      hlsRef.current.subtitleTrack = trackId;
    }
    setCurrentSubtitle(trackId);
    setShowSubtitleMenu(false);
    if (trackId === -1) {
      info('字幕已关闭');
    } else {
      const track = availableSubtitles.find((t) => t.id === trackId);
      info(`字幕已切换为: ${track?.name || `字幕轨 ${trackId + 1}`}`);
    }
  };

  const srtToVtt = (srtText: string): string => {
    return (
      'WEBVTT\n\n' +
      srtText
        .replace(/\r\n/g, '\n')
        .replace(/\r/g, '\n')
        .replace(/(\d{2}:\d{2}:\d{2}),(\d{3})/g, '$1.$2')
    );
  };

  const handleCustomSubtitleFile = (file: File) => {
    const isSrt = file.name.toLowerCase().endsWith('.srt');
    const isVtt = file.name.toLowerCase().endsWith('.vtt');
    if (!isSrt && !isVtt) {
      info('仅支持 .vtt 或 .srt 格式的字幕文件');
      return;
    }

    const reader = new FileReader();
    reader.onload = (e) => {
      let content = (e.target?.result as string) || '';
      if (isSrt) {
        content = srtToVtt(content);
      }
      rawCustomVttRef.current = content;
      const shifted = subtitleOffset !== 0 ? shiftVttTimestamps(content, subtitleOffset) : content;
      const blob = new Blob([shifted], { type: 'text/vtt;charset=utf-8' });
      if (customSubtitleUrlRef.current) {
        URL.revokeObjectURL(customSubtitleUrlRef.current);
      }
      const objUrl = URL.createObjectURL(blob);
      customSubtitleUrlRef.current = objUrl;
      setCustomSubtitleUrl(objUrl);
      setCustomSubtitleName(file.name);
      if (hlsRef.current) hlsRef.current.subtitleTrack = -1;
      setCurrentSubtitle(-2);
      setShowSubtitleMenu(false);
      success(`成功加载外挂字幕: ${file.name}`);
    };
    reader.readAsText(file, 'utf-8');
  };

  // Audio boost (100% -> 150% -> 200% -> 300%) via Web Audio API
  const audioCtxRef = useRef<AudioContext | null>(null);
  const gainNodeRef = useRef<GainNode | null>(null);
  const [audioGainMultiplier, setAudioGainMultiplier] = useState<number>(() => {
    try {
      const saved = parseFloat(localStorage.getItem('zy_player_audio_gain') || '1.0');
      if ([1.0, 1.5, 2.0, 3.0].includes(saved)) return saved;
    } catch (_) {}
    return 1.0;
  });
  // Changing this key recreates the <video> element. Required when a Web Audio source node
  // (bound for the element's lifetime) must be discarded before playing a cross-origin URL,
  // otherwise the tainted element's audio would be muted by the browser.
  const [videoEpoch, setVideoEpoch] = useState(0);

  // A MediaElementAudioSourceNode can only be created once for a given <video> element.
  // Keep the AudioContext alive across same-origin episode/source changes and close it only
  // when the player unmounts; closing it on every episode change made every later gain
  // toggle fail with InvalidStateError and disabled audio boost permanently.
  useEffect(() => {
    return () => {
      if (audioCtxRef.current && audioCtxRef.current.state !== 'closed') {
        audioCtxRef.current.close().catch(() => {});
      }
      audioCtxRef.current = null;
      gainNodeRef.current = null;
    };
  }, []);

  // Web Audio silences cross-origin media without CORS. If gain is active (or persisted) and
  // the player switches to an external URL, tear down the audio graph and recreate the
  // <video> element so native audio is restored instead of playing silence.
  useEffect(() => {
    if (isCrossOriginSafe) return;
    if (!audioCtxRef.current && audioGainMultiplier <= 1) return;

    if (audioCtxRef.current) {
      if (audioCtxRef.current.state !== 'closed') {
        audioCtxRef.current.close().catch(() => {});
      }
      audioCtxRef.current = null;
    }
    gainNodeRef.current = null;
    if (audioGainMultiplier > 1) {
      setAudioGainMultiplier(1);
      try {
        localStorage.setItem('zy_player_audio_gain', '1');
      } catch (_) {}
    }
    setVideoEpoch((epoch) => epoch + 1);
    info('当前线路为跨域外链，已自动关闭 Web Audio 音量增强以恢复原生音频');
  }, [currentEp?.url, audioGainMultiplier, isCrossOriginSafe, info]);

  // Shortcut help modal & Episode drawer & Fullscreen
  const [showHelpModal, setShowHelpModal] = useState<boolean>(false);
  const [showEpisodeDrawer, setShowEpisodeDrawer] = useState<boolean>(false);
  const [, setIsFullscreen] = useState<boolean>(false);

  useEffect(() => {
    const handleFullscreenChange = () => {
      const isFs = Boolean(document.fullscreenElement);
      setIsFullscreen(isFs);
      if (!isFs) {
        setShowEpisodeDrawer(false);
      }
    };
    document.addEventListener('fullscreenchange', handleFullscreenChange);
    return () => document.removeEventListener('fullscreenchange', handleFullscreenChange);
  }, []);

  // Auto scroll to active episode in fullscreen drawer
  useEffect(() => {
    if (showEpisodeDrawer && drawerActiveEpRef.current) {
      drawerActiveEpRef.current.scrollIntoView({ block: 'center', behavior: 'smooth' });
    }
  }, [showEpisodeDrawer, currentEpIdx]);

  const cycleAudioGain = () => {
    const video = videoRef.current;
    if (!video) return;
    if (!isCrossOriginSafe) {
      info('当前线路受浏览器跨域限制，无法启用 Web Audio 音量增强，请切换同源/本地线路后重试');
      return;
    }

    const nextMultiplier =
      audioGainMultiplier === 1.0
        ? 1.5
        : audioGainMultiplier === 1.5
        ? 2.0
        : audioGainMultiplier === 2.0
        ? 3.0
        : 1.0;
    try {
      if (!audioCtxRef.current) {
        const AudioCtx = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
        if (AudioCtx) {
          const ctx = new AudioCtx();
          audioCtxRef.current = ctx;
          const gainNode = ctx.createGain();
          gainNodeRef.current = gainNode;
          const src = ctx.createMediaElementSource(video);
          src.connect(gainNode);
          gainNode.connect(ctx.destination);
        }
      }

      if (audioCtxRef.current && audioCtxRef.current.state === 'suspended') {
        audioCtxRef.current.resume();
      }

      if (gainNodeRef.current) {
        gainNodeRef.current.gain.value = nextMultiplier;
      }
      setAudioGainMultiplier(nextMultiplier);
      try {
        localStorage.setItem('zy_player_audio_gain', String(nextMultiplier));
      } catch (_) {}
      if (nextMultiplier > 1.0) {
        showHud(`弱音放大: ${Math.round(nextMultiplier * 100)}%`, 'volume');
        info(`已启用弱音放大: ${Math.round(nextMultiplier * 100)}% (快捷键: B)`);
      } else {
        showHud('音量增强已恢复标准 (100%)', 'volume');
        info('音量增强已恢复标准 (100%)');
      }
    } catch (err) {
      console.warn('Web Audio gain adjustment not supported for this stream:', err);
      info('当前源受跨域安全限制，暂不支持 Web Audio 增益');
    }
  };

  const handleLevelChange = (levelId: number) => {
    if (!hlsRef.current) return;
    hlsRef.current.currentLevel = levelId;
    setCurrentLevel(levelId);
    setShowLevelMenu(false);
    if (levelId === -1) {
      info('画质已切换为: 自动码率 (ABR)');
    } else {
      const lvl = availableLevels.find((l) => l.id === levelId);
      info(`画质已锁定为: ${lvl?.label || '未知'}`);
    }
  };

  // Storage key for resume
  const progressKey = `zy_prog_${detail.vodId}_${currentEp.name}`;

  // Apply volume to video element
  useEffect(() => {
    if (videoRef.current) {
      videoRef.current.volume = volume;
      videoRef.current.muted = muted;
    }
  }, [volume, muted]);

  useEffect(() => {
    if (!currentEp?.url || !videoRef.current) return;
    setError(null);

    if (hlsRef.current) {
      hlsRef.current.destroy();
      hlsRef.current = null;
    }
    setAvailableLevels([]);
    setCurrentLevel(-1);
    setShowLevelMenu(false);
    setAvailableAudioTracks([]);
    setCurrentAudioTrack(0);
    setShowAudioMenu(false);
    setAvailableSubtitles([]);
    setCurrentSubtitle((prev) => (prev >= 0 ? -1 : prev));
    setShowSubtitleMenu(false);

    const video = videoRef.current;
    const url = currentEp.url;

    // Apply remembered volume and playback rate
    video.volume = volume;
    video.muted = muted;
    if (playbackRate) {
      video.playbackRate = playbackRate;
    }

    let hasAppliedTime = false;
    const applySavedTime = async () => {
      if (hasAppliedTime) return;
      hasAppliedTime = true;
      let savedSec = 0;
      if (pendingResumeTimeRef.current > 5) {
        savedSec = pendingResumeTimeRef.current;
        pendingResumeTimeRef.current = 0;
      } else {
        const titleProgressKey = `zy_prog_title_${detail.vodName.trim()}_${currentEp.name}`;
        try {
          const saved = localStorage.getItem(titleProgressKey) || localStorage.getItem(progressKey);
          if (saved) savedSec = parseFloat(saved);
        } catch (_) {}

        // Check cloud watch history for cross-device sync
        try {
          const cloudHist = await api.getVideoWatchHistory(detail.vodName);
          const currentEpNum = parseEpisodeNum(currentEp.name);
          let matched = cloudHist.find((h) => h.episodeName.trim() === currentEp.name.trim());
          if (!matched && currentEpNum !== null) {
            matched = cloudHist.find((h) => parseEpisodeNum(h.episodeName) === currentEpNum);
          }
          if (matched && matched.progressSeconds > 5) {
            savedSec = Math.max(savedSec, matched.progressSeconds);
          }
        } catch (_) {}
      }

      if (savedSec > 5 && video) {
        video.currentTime = savedSec;
        setResumedTime(savedSec);
        info(`已自动恢复至上次播放进度: ${formatTime(savedSec)}`);
      } else if (autoSkipIntro && skipIntroSec > 0 && video) {
        video.currentTime = skipIntroSec;
        info(`已自动跳过片头 (+${skipIntroSec}s): ${formatTime(skipIntroSec)}`);
      }
    };
    applySavedTimeRef.current = applySavedTime;

    const isTsStream = /\.ts($|\?)/i.test(url);
    const isDirectVideo =
      !isTsStream && (
        url.includes('/downloads/') ||
        url.includes('/api/download/') ||
        /\.(mp4|mkv|webm|mov|flv|avi)($|\?)/i.test(url)
      );
    const shouldUseHls = isTsStream || (!isDirectVideo && (url.includes('.m3u8') || !/\.\w{2,4}($|\?)/.test(url)));

    if (Hls.isSupported() && shouldUseHls) {
      const hls = new Hls({
        enableWorker: true,
        lowLatencyMode: true,
        backBufferLength: 90,
      });
      hlsRef.current = hls;

      // Bounded fatal-error recovery: hls.js can emit fatal NETWORK/MEDIA errors
      // repeatedly (e.g. permanent 403/404 or corrupt stream). Without a cap, calling
      // startLoad()/recoverMediaError() in a loop would spin forever and keep the error
      // overlay up. A successful fragment resets the budget.
      let networkRetries = 0;
      let mediaRetries = 0;
      const MAX_NETWORK_RETRIES = 2;
      const MAX_MEDIA_RETRIES = 2;

      hls.on(Hls.Events.FRAG_LOADED, () => {
        networkRetries = 0;
        mediaRetries = 0;
        // Recovery succeeded: remove the "recovering" error overlay.
        setError(null);
      });

      if (isTsStream) {
        // Raw MPEG-TS cannot be decoded natively by Chrome/Edge/Firefox <video>.
        // Wrap standalone .ts in a virtual single-segment M3U8 manifest so HLS.js demuxes it via MSE seamlessly.
        const m3u8Content = `#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:7200\n#EXTINF:7200.0,\n${url}\n#EXT-X-ENDLIST`;
        const blob = new Blob([m3u8Content], { type: 'application/vnd.apple.mpegurl' });
        const virtualUrl = URL.createObjectURL(blob);
        virtualM3u8UrlRef.current = virtualUrl;
        hls.loadSource(virtualUrl);
      } else {
        hls.loadSource(url);
      }
      hls.attachMedia(video);

      const updateAudioTracks = () => {
        if (hls.audioTracks && hls.audioTracks.length > 1) {
          const parsed = hls.audioTracks.map((t, idx) => ({
            id: idx,
            name: t.name || t.lang || `音轨 ${idx + 1}`,
            lang: t.lang || '',
          }));
          setAvailableAudioTracks((prev) => {
            if (
              prev.length === parsed.length &&
              prev.every((p, i) => p.id === parsed[i].id && p.name === parsed[i].name && p.lang === parsed[i].lang)
            ) {
              return prev;
            }
            return parsed;
          });
          setCurrentAudioTrack((prev) => {
            const currentTrack = hls.audioTrack;
            return currentTrack >= 0 && currentTrack < parsed.length ? currentTrack : prev;
          });
        } else {
          setAvailableAudioTracks((prev) => (prev.length === 0 ? prev : []));
          setCurrentAudioTrack(0);
        }
      };

      const updateSubtitleTracks = () => {
        if (hls.subtitleTracks && hls.subtitleTracks.length > 0) {
          const parsed = hls.subtitleTracks.map((t, idx) => ({
            id: idx,
            name: t.name || t.lang || `字幕轨 ${idx + 1}`,
            lang: t.lang || '',
          }));
          setAvailableSubtitles((prev) => {
            if (
              prev.length === parsed.length &&
              prev.every((p, i) => p.id === parsed[i].id && p.name === parsed[i].name && p.lang === parsed[i].lang)
            ) {
              return prev;
            }
            return parsed;
          });
          setCurrentSubtitle((prev) => (prev === -2 ? -2 : hls.subtitleTrack));
        } else {
          setAvailableSubtitles((prev) => (prev.length === 0 ? prev : []));
          setCurrentSubtitle((prev) => (prev === -2 ? -2 : -1));
        }
      };

      hls.on(Hls.Events.MANIFEST_PARSED, () => {
        setError(null);
        applySavedTime();
        if (hls.levels && hls.levels.length > 1) {
          const parsed = hls.levels.map((lvl, idx) => ({
            id: idx,
            label: lvl.height ? `${lvl.height}P` : lvl.bitrate ? `${Math.round(lvl.bitrate / 1000)}k` : `清晰度 ${idx + 1}`,
            height: lvl.height || 0,
            bitrate: lvl.bitrate || 0,
          }));
          setAvailableLevels(parsed);
          setCurrentLevel(hls.currentLevel);
        } else {
          setAvailableLevels([]);
          setCurrentLevel(-1);
        }
        updateAudioTracks();
        updateSubtitleTracks();
        video.play().catch(() => {});
      });

      hls.on(Hls.Events.AUDIO_TRACKS_UPDATED, () => {
        updateAudioTracks();
      });

      hls.on(Hls.Events.AUDIO_TRACK_SWITCHED, (_, data) => {
        if (data && typeof data.id === 'number') {
          setCurrentAudioTrack(data.id);
        }
      });

      hls.on(Hls.Events.SUBTITLE_TRACKS_UPDATED, () => {
        updateSubtitleTracks();
      });

      hls.on(Hls.Events.SUBTITLE_TRACK_SWITCH, (_, data) => {
        if (data && typeof data.id === 'number') {
          setCurrentSubtitle(data.id);
        }
      });

      hls.on(Hls.Events.ERROR, (_, data) => {
        if (!data.fatal) return;
        if (hlsRef.current !== hls) return;
        switch (data.type) {
          case Hls.ErrorTypes.NETWORK_ERROR:
            if (networkRetries < MAX_NETWORK_RETRIES) {
              networkRetries += 1;
              setError(`网络连接错误，正在尝试恢复 (${networkRetries}/${MAX_NETWORK_RETRIES})...`);
              hls.startLoad();
            } else {
              setError('播放源网络加载失败，可能是线路已失效或存在防盗链限制，请重试或切换线路');
              hls.destroy();
              hlsRef.current = null;
            }
            break;
          case Hls.ErrorTypes.MEDIA_ERROR:
            if (mediaRetries < MAX_MEDIA_RETRIES) {
              mediaRetries += 1;
              setError(`媒体解析错误，正在尝试自动恢复 (${mediaRetries}/${MAX_MEDIA_RETRIES})...`);
              hls.recoverMediaError();
            } else {
              setError(
                isTsStream
                  ? '当前视频为 TS 封装格式。若浏览器无法解码，建议在“系统设置”中配置 FFmpeg 自动转封装为 MP4，或点击右上角下载后使用本地播放器观看。'
                  : '视频解码恢复失败，请重试本源或切换线路'
              );
              hls.destroy();
              hlsRef.current = null;
            }
            break;
          default:
            setError(`播放源加载失败 (${data.details})`);
            hls.destroy();
            hlsRef.current = null;
            break;
        }
      });
    } else if (shouldUseHls && video.canPlayType('application/vnd.apple.mpegurl')) {
      video.src = url;
      if (video.readyState >= 1) {
        applySavedTime();
      }
      video.play().catch(() => {});
    } else {
      video.src = url;
      if (video.readyState >= 1) {
        applySavedTime();
      }
      video.play().catch(() => {});
    }

    return () => {
      applySavedTimeRef.current = null;
      try {
        video.pause();
      } catch (_) {}
      if (hlsRef.current) {
        hlsRef.current.destroy();
        hlsRef.current = null;
      }
      setAvailableLevels([]);
      setCurrentLevel(-1);
      setShowLevelMenu(false);
      setAvailableAudioTracks([]);
      setCurrentAudioTrack(0);
      setShowAudioMenu(false);
      setAvailableSubtitles([]);
      setCurrentSubtitle(-1);
      setShowSubtitleMenu(false);
      if (virtualM3u8UrlRef.current) {
        URL.revokeObjectURL(virtualM3u8UrlRef.current);
        virtualM3u8UrlRef.current = null;
      }
      if (customSubtitleUrlRef.current) {
        URL.revokeObjectURL(customSubtitleUrlRef.current);
        customSubtitleUrlRef.current = null;
      }
      setCustomSubtitleUrl(null);
      setCustomSubtitleName(null);
      rawCustomVttRef.current = '';
    };
    // Volume/muted/rate/skip-intro are applied as a snapshot when an episode loads on purpose:
    // adding them here would tear down and re-create the HLS session whenever the user nudges
    // the volume. Later changes are handled by their dedicated effects.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentEpIdx, currentPlaylistIdx, currentEp?.url, streamReloadKey, videoEpoch]);

  useEffect(() => {
    // The <video> element is recreated when videoEpoch changes (see key={videoEpoch}),
    // so bind this cleanup to the element that was current for this epoch.
    const video = videoRef.current;
    return () => {
      // Exit Picture-in-Picture mode if active to prevent orphaned floating window
      if (typeof document !== 'undefined' && document.pictureInPictureElement) {
        document.exitPictureInPicture().catch(() => {});
      }
      if (video) {
        try {
          video.pause();
          video.removeAttribute('src');
          video.load();
        } catch (_) {}
      }
      if (virtualM3u8UrlRef.current) {
        URL.revokeObjectURL(virtualM3u8UrlRef.current);
        virtualM3u8UrlRef.current = null;
      }
      if (customSubtitleUrlRef.current) {
        URL.revokeObjectURL(customSubtitleUrlRef.current);
        customSubtitleUrlRef.current = null;
      }
    };
  }, [videoEpoch]);

  // Auto-play next episode settings & states
  const [autoPlayNext, setAutoPlayNext] = useState<boolean>(() => {
    try {
      const saved = localStorage.getItem('zy_player_autoplay_next');
      return saved !== 'false';
    } catch (_) {
      return true;
    }
  });

  const toggleAutoPlayNext = () => {
    setAutoPlayNext((prev) => {
      const next = !prev;
      try {
        localStorage.setItem('zy_player_autoplay_next', String(next));
      } catch (_) {}
      info(next ? '已开启剧集自动连播功能' : '已关闭剧集自动连播功能');
      return next;
    });
  };

  const [nextEpCountdown, setNextEpCountdown] = useState<number | null>(null);
  const countdownTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const hasTriggeredEndRef = useRef<boolean>(false);

  // Reset countdown and end flag whenever active episode or playlist changes
  useEffect(() => {
    hasTriggeredEndRef.current = false;
    if (countdownTimerRef.current) {
      if (countdownTimerRef.current) clearTimeout(countdownTimerRef.current);
      countdownTimerRef.current = null;
    }
    setNextEpCountdown(null);
  }, [currentEpIdx, currentPlaylistIdx]);

  const triggerNextEpisodeTransition = () => {
    const totalEps = activePlaylist?.episodes?.length || 0;
    if (hasTriggeredEndRef.current) return;
    if (currentEpIdx >= totalEps - 1) {
      hasTriggeredEndRef.current = true;
      info('已播放至最后一集，全剧播放完毕');
      return;
    }
    hasTriggeredEndRef.current = true;

    if (!autoPlayNext) {
      info(`本集播放完毕: ${currentEp.name}`);
      return;
    }

    // Trigger 3s interactive countdown banner before advancing
    setNextEpCountdown(3);
  };

  // Auto-next countdown timer effect
  useEffect(() => {
    if (nextEpCountdown === null) return;
    if (nextEpCountdown <= 0) {
      setNextEpCountdown(null);
      if (currentEpIdx < (activePlaylist?.episodes?.length || 0) - 1) {
        const nextIdx = currentEpIdx + 1;
        setCurrentEpIdx(nextIdx);
        success(`正在自动播放下一集: ${activePlaylist?.episodes?.[nextIdx]?.name || ''}`);
      }
      return;
    }

    countdownTimerRef.current = setTimeout(() => {
      setNextEpCountdown((prev) => (prev !== null ? prev - 1 : null));
    }, 1000);

    return () => {
      if (countdownTimerRef.current) clearTimeout(countdownTimerRef.current);
    };
  }, [nextEpCountdown, currentEpIdx, activePlaylist, success]);

  const proceedToNextEpisodeImmediately = () => {
    if (countdownTimerRef.current) clearTimeout(countdownTimerRef.current);
    setNextEpCountdown(null);
    if (currentEpIdx < (activePlaylist?.episodes?.length || 0) - 1) {
      const nextIdx = currentEpIdx + 1;
      setCurrentEpIdx(nextIdx);
      success(`正在播放下一集: ${activePlaylist?.episodes?.[nextIdx]?.name || ''}`);
    }
  };

  const cancelNextEpCountdown = () => {
    if (countdownTimerRef.current) clearTimeout(countdownTimerRef.current);
    setNextEpCountdown(null);
    info('已取消自动播放下一集');
  };

  const lastSavedTimeRef = useRef<number>(0);

  // Throttled save of playback time (once every 3 seconds to avoid micro-stutters from frequent sync disk I/O)
  const handleTimeUpdate = () => {
    if (!videoRef.current) return;
    const curTime = videoRef.current.currentTime;
    const dur = videoRef.current.duration;

    // Near-end fallback detection: auto-advance if video reaches near duration end even if ended event fails to fire
    if (dur > 8 && curTime >= dur - 0.7 && !videoRef.current.paused && !hasTriggeredEndRef.current) {
      triggerNextEpisodeTransition();
    }
    // If user seeks backward, reset end trigger
    if (hasTriggeredEndRef.current && dur > 8 && curTime < dur - 2) {
      hasTriggeredEndRef.current = false;
      if (countdownTimerRef.current) clearTimeout(countdownTimerRef.current);
      setNextEpCountdown(null);
    }

    if (curTime > 5 && Math.abs(curTime - lastSavedTimeRef.current) >= 3) {
      lastSavedTimeRef.current = curTime;
      try {
        localStorage.setItem(progressKey, String(curTime));
        localStorage.setItem(`zy_prog_title_${detail.vodName.trim()}_${currentEp.name}`, String(curTime));
      } catch (_) {}

      // Debounced cloud sync every 15 seconds
      if (Math.abs(curTime - lastCloudSyncRef.current) >= 15) {
        lastCloudSyncRef.current = curTime;
        syncWatchHistoryToCloud(curTime, dur || 0);
      }
    }
  };

  const flushSaveTime = (isBeacon = false) => {
    if (videoRef.current && videoRef.current.currentTime > 5) {
      const cur = videoRef.current.currentTime;
      const dur = videoRef.current.duration || 0;
      try {
        localStorage.setItem(progressKey, String(cur));
        localStorage.setItem(`zy_prog_title_${detail.vodName.trim()}_${currentEp.name}`, String(cur));
      } catch (_) {}
      syncWatchHistoryToCloud(cur, dur, isBeacon);
    }
  };

  // Latest-ref: the unload listeners below are re-registered per episode, but must always
  // persist via the current flushSaveTime closure.
  const flushSaveTimeRef = useRef(flushSaveTime);
  flushSaveTimeRef.current = flushSaveTime;

  // Save exact progress immediately upon tab unload, pagehide, or mobile app backgrounding via keepalive fetch
  useEffect(() => {
    const handleUnload = () => {
      flushSaveTimeRef.current(true);
    };
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        flushSaveTimeRef.current(true);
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
  }, [progressKey, detail.vodName, currentEp.name, detail.sourceName, detail.vodPic]);

  const handleVolumeChange = () => {
    if (videoRef.current) {
      const v = videoRef.current.volume;
      const m = videoRef.current.muted;
      setVolume(v);
      setMuted(m);
      try {
        localStorage.setItem('zy_player_volume', String(v));
        localStorage.setItem('zy_player_muted', String(m));
      } catch (_) {}
    }
  };

  // Auto-play next episode on ended
  const handleVideoEnded = () => {
    triggerNextEpisodeTransition();
  };

  // Direct video / native playback error handler
  const handleVideoError = () => {
    // If hls.js is active, it handles streaming errors via hls.on(Hls.Events.ERROR)
    if (hlsRef.current) return;

    const v = videoRef.current;
    if (!v || !v.error) {
      setError('视频播放异常，请尝试重试或切换播放源');
      return;
    }

    switch (v.error.code) {
      case 1: // MediaError.MEDIA_ERR_ABORTED
        // Video loading aborted by user or script, do not display error
        break;
      case 2: // MediaError.MEDIA_ERR_NETWORK
        setError('网络连接异常或媒体文件下载中断，请检查网络或点击重试');
        break;
      case 3: // MediaError.MEDIA_ERR_DECODE
        setError('视频解码失败，媒体文件可能损坏或浏览器缺少对应解码器');
        break;
      case 4: // MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED:
        setError('当前视频格式或媒体地址不受浏览器支持 (如 raw .ts 封装或直链失效)，请尝试切换播放源');
        break;
      default:
        setError(`视频加载失败 (${v.error.message || '未知错误'})，请点击重试或切换播放源`);
        break;
    }
  };

  const handleRateChange = (rate: number) => {
    setPlaybackRate(rate);
    try {
      localStorage.setItem('zy_player_default_rate', String(rate));
    } catch (_) {}
    if (videoRef.current) {
      videoRef.current.playbackRate = rate;
    }
    showHud(`${rate}x`, 'speed', 800);
  };

  const adjustPlaybackRate = (delta: number) => {
    setPlaybackRate((prev) => {
      const next = Math.max(0.5, Math.min(3.0, Math.round((prev + delta) * 10) / 10));
      try {
        localStorage.setItem('zy_player_default_rate', String(next));
      } catch (_) {}
      if (videoRef.current) {
        videoRef.current.playbackRate = next;
      }
      showHud(`${next.toFixed(1)}x`, 'speed', 800);
      return next;
    });
  };

  const handleNextEp = () => {
    if (activePlaylist?.episodes && currentEpIdx < activePlaylist.episodes.length - 1) {
      setCurrentEpIdx(currentEpIdx + 1);
    }
  };

  const handlePrevEp = () => {
    if (currentEpIdx > 0) {
      setCurrentEpIdx(currentEpIdx - 1);
    }
  };

  const handleFullscreen = () => {
    if (document.fullscreenElement) {
      if (document.exitFullscreen) {
        document.exitFullscreen();
      }
    } else {
      const target = containerRef.current || videoRef.current;
      if (target && target.requestFullscreen) {
        target.requestFullscreen().catch(() => {
          if (videoRef.current?.requestFullscreen) {
            videoRef.current.requestFullscreen();
          }
        });
      }
    }
  };

  const handleTogglePiP = async () => {
    const video = videoRef.current;
    if (!video) return;
    try {
      if (document.pictureInPictureElement) {
        await document.exitPictureInPicture();
        info('已退出画中画模式');
      } else if (document.pictureInPictureEnabled) {
        await video.requestPictureInPicture();
        info('已开启小窗画中画');
      } else {
        info('当前浏览器不支持画中画');
      }
    } catch (err) {
      console.warn('PiP failed:', err);
      info(`画中画切换失败: ${getErrorMessage(err) || err}`);
    }
  };

  const handleSkipIntro = () => {
    const video = videoRef.current;
    if (!video) return;
    video.currentTime = Math.min(video.duration || 999999, video.currentTime + skipIntroSec);
    info(`已跳过片头 (+${skipIntroSec}s): ${formatTime(video.currentTime)}`);
  };

  const handleSwitchSource = async (source: AggregatedSource) => {
    const isCurrent =
      (source.sourceId === detail.sourceId && String(source.vodId) === String(detail.vodId)) ||
      (source.sourceId === detail.sourceId && (!detail.vodId || !source.vodId)) ||
      (source.sourceName === detail.sourceName && String(source.vodId) === String(detail.vodId));
    if (!onSwitchSource || isCurrent) return;

    // Seamlessly preserve current episode name & playback timestamp before switching
    const currentEpName = currentEp?.name || '';
    const curTime = videoRef.current?.currentTime || 0;
    if (curTime > 5) {
      pendingResumeTimeRef.current = curTime;
    }
    pendingResumeEpNameRef.current = currentEpName;

    setSwitchingSource(true);
    setSwitchingSourceId(source.sourceId);
    try {
      await onSwitchSource(source);
      setCurrentPlaylistIdx(0);
    } finally {
      setSwitchingSource(false);
      setSwitchingSourceId(null);
    }
  };

  // Keep ref of open popovers/menus & interactive states for shortcuts & ESC handling without stale closure
  const menusRef = useRef({
    showHelpModal,
    showLevelMenu,
    showAudioMenu,
    showSubtitleMenu,
    showEpisodeDrawer,
    isScreenLocked,
    nextEpCountdown,
    currentSubtitle,
    availableSubtitles,
    customSubtitleName,
  });
  useEffect(() => {
    menusRef.current = {
      showHelpModal,
      showLevelMenu,
      showAudioMenu,
      showSubtitleMenu,
      showEpisodeDrawer,
      isScreenLocked,
      nextEpCountdown,
      currentSubtitle,
      availableSubtitles,
      customSubtitleName,
    };
  });

  // Latest handler refs: the global keyboard listener below is registered once per
  // lock/close change, but shortcut closures must read the current episode/settings state.
  const shortcutHandlersRef = useRef({
    adjustPlaybackRate,
    cancelNextEpCountdown,
    cycleAspectRatio,
    cycleAudioGain,
    handleCaptureSnapshot,
    handleNextEp,
    handleSkipIntro,
    handleSubtitleChange,
    handleTogglePiP,
    proceedToNextEpisodeImmediately,
    toggleAutoPlayNext,
    toggleMaximized,
  });
  shortcutHandlersRef.current = {
    adjustPlaybackRate,
    cancelNextEpCountdown,
    cycleAspectRatio,
    cycleAudioGain,
    handleCaptureSnapshot,
    handleNextEp,
    handleSkipIntro,
    handleSubtitleChange,
    handleTogglePiP,
    proceedToNextEpisodeImmediately,
    toggleAutoPlayNext,
    toggleMaximized,
  };

  // Keyboard Shortcuts Support: Space, ArrowLeft, ArrowRight, ArrowUp, ArrowDown, F, M, Escape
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
            shortcutHandlersRef.current.handleSkipIntro();
          } else {
            video.currentTime = Math.min(video.duration || 999999, video.currentTime + 5);
            info(`快进: ${formatTime(video.currentTime)}`);
          }
          break;

        case 'KeyP':
          e.preventDefault();
          shortcutHandlersRef.current.handleTogglePiP();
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
          handleFullscreen();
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
            shortcutHandlersRef.current.handleSubtitleChange(-1);
            info('字幕已关闭 (快捷键: C)');
          } else if (menusRef.current.availableSubtitles.length > 0) {
            shortcutHandlersRef.current.handleSubtitleChange(0);
            info(`字幕已开启: ${menusRef.current.availableSubtitles[0].name} (快捷键: C)`);
          } else if (menusRef.current.customSubtitleName) {
            shortcutHandlersRef.current.handleSubtitleChange(-2);
            info(`已开启外挂字幕: ${menusRef.current.customSubtitleName} (快捷键: C)`);
          } else {
            info('当前无可用字幕轨，可点击右下角按钮导入本地字幕');
          }
          break;

        case 'KeyR':
          e.preventDefault();
          shortcutHandlersRef.current.cycleAspectRatio();
          break;

        case 'KeyB':
          e.preventDefault();
          shortcutHandlersRef.current.cycleAudioGain();
          break;

        case 'BracketLeft':
          e.preventDefault();
          shortcutHandlersRef.current.adjustPlaybackRate(-0.1);
          break;

        case 'BracketRight':
          e.preventDefault();
          shortcutHandlersRef.current.adjustPlaybackRate(0.1);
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
          shortcutHandlersRef.current.toggleMaximized();
          break;

        case 'KeyA':
          e.preventDefault();
          shortcutHandlersRef.current.toggleAutoPlayNext();
          break;

        case 'KeyN':
          e.preventDefault();
          shortcutHandlersRef.current.handleNextEp();
          break;

        case 'KeyS':
          e.preventDefault();
          shortcutHandlersRef.current.handleCaptureSnapshot();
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
            shortcutHandlersRef.current.proceedToNextEpisodeImmediately();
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
            shortcutHandlersRef.current.cancelNextEpCountdown();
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
        if (longPressTimerRef.current) clearTimeout(longPressTimerRef.current);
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
    // Shortcut handlers are read through shortcutHandlersRef so the listener only needs to
    // re-register when lock/long-press state or close callback changes.
  }, [onClose, isLongPressingSpeed, info]);

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/85 backdrop-blur-md p-2 sm:p-4 overflow-y-auto"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        className={`relative w-full bg-slate-900/95 backdrop-blur-xl border border-slate-800 rounded-2xl ring-1 ring-indigo-500/30 shadow-[0_12px_45px_-10px_rgba(99,102,241,0.3)] overflow-hidden flex flex-col transition-all duration-200 scale-100 animate-in zoom-in-95 ${
          isMaximized
            ? 'max-w-[98vw] h-[95vh] max-h-[95vh]'
            : 'max-w-5xl max-h-[92vh]'
        }`}
      >
        {/* Header */}
        <PlayerHeader
          title={detail.vodName}
          currentEpName={currentEp.name}
          sourceName={detail.sourceName}
          autoSkipIntro={autoSkipIntro}
          skipIntroSec={skipIntroSec}
          toggleAutoSkipIntro={toggleAutoSkipIntro}
          isMaximized={isMaximized}
          toggleMaximized={toggleMaximized}
          onDownloadCurrentEp={
            onDownloadEpisodes
              ? () => {
                  onDownloadEpisodes([currentEp]);
                }
              : undefined
          }
          onClose={onClose}
        />

        {/* Main Stage: Two-Column Theater Layout on desktop when maximized, vertical when normal */}
        <div
          className={`flex flex-1 min-h-0 ${
            isMaximized ? 'flex-col lg:flex-row overflow-hidden' : 'flex-col overflow-y-auto'
          }`}
        >
          {/* Left Column: Video Stage + Bottom Controls */}
          <div
            className={`flex flex-col bg-slate-950 min-w-0 min-h-0 ${
              isMaximized ? 'lg:flex-1 lg:overflow-hidden' : 'shrink-0'
            }`}
          >
            {/* Video Player Box */}
            <div
              ref={containerRef}
              onDoubleClick={handleContainerDoubleClick}
              onMouseDown={handleMouseDown}
              onMouseUp={handleMouseUp}
              onMouseLeave={handleMouseUp}
              onTouchStart={handleTouchStart}
              onTouchMove={handleTouchMove}
              onTouchEnd={handleTouchEnd}
              className={`relative bg-black flex items-center justify-center group overflow-hidden select-none cursor-pointer ${
                isMaximized ? 'aspect-video lg:aspect-auto lg:flex-1 min-h-0' : 'aspect-video'
              }`}
            >
          <video
            key={videoEpoch}
            ref={videoRef}
            controls
            playsInline
            crossOrigin={isCrossOriginSafe ? 'anonymous' : undefined}
            onTimeUpdate={handleTimeUpdate}
            onPause={() => flushSaveTime(false)}
            onVolumeChange={handleVolumeChange}
            onEnded={handleVideoEnded}
            onError={handleVideoError}
            onWaiting={handleVideoWaiting}
            onLoadedMetadata={() => {
              if (videoRef.current && playbackRate) {
                videoRef.current.playbackRate = playbackRate;
              }
              if (!hlsRef.current) {
                applySavedTimeRef.current?.();
              }
            }}
            onPlaying={() => {
              clearStallWarning();
              if (videoRef.current && playbackRate && !isLongPressingSpeed) {
                videoRef.current.playbackRate = playbackRate;
              }
            }}
            onCanPlay={clearStallWarning}
            className={`transition-all duration-150 ${
              ASPECT_RATIO_OPTIONS.find((o) => o.id === aspectRatio)?.videoClass || 'w-full h-full object-contain'
            }`}
            style={{
              filter: brightness !== 1 ? `brightness(${brightness})` : undefined,
            }}
          >
            {customSubtitleUrl && currentSubtitle === -2 && (
              <track
                key={customSubtitleUrl}
                kind="subtitles"
                src={customSubtitleUrl}
                srcLang="zh"
                label={customSubtitleName || '外挂字幕'}
                default
              />
            )}
          </video>

          {/* Double-tap / double-click Seek Ripples */}
          {seekRipple === 'left' && (
            <div className="absolute inset-y-0 left-0 w-1/3 bg-white/10 backdrop-blur-xs flex flex-col items-center justify-center rounded-r-full pointer-events-none animate-in fade-in zoom-in-90 duration-150 z-30">
              <div className="flex items-center space-x-1.5 text-white bg-black/70 px-4 py-2 rounded-full border border-white/20 shadow-xl">
                <Rewind className="w-5 h-5 text-indigo-400 animate-pulse" />
                <span className="font-bold text-xs tracking-wider">-10 秒</span>
              </div>
            </div>
          )}
          {seekRipple === 'right' && (
            <div className="absolute inset-y-0 right-0 w-1/3 bg-white/10 backdrop-blur-xs flex flex-col items-center justify-center rounded-l-full pointer-events-none animate-in fade-in zoom-in-90 duration-150 z-30">
              <div className="flex items-center space-x-1.5 text-white bg-black/70 px-4 py-2 rounded-full border border-white/20 shadow-xl">
                <FastForward className="w-5 h-5 text-indigo-400 animate-pulse" />
                <span className="font-bold text-xs tracking-wider">+10 秒</span>
              </div>
            </div>
          )}

          {/* Long press 2.0x fast-forward HUD overlay */}
          {isLongPressingSpeed && (
            <div className="absolute top-6 left-1/2 -translate-x-1/2 z-40 bg-black/85 backdrop-blur-md border border-amber-500/50 text-amber-300 px-4 py-1.5 rounded-full text-xs font-semibold flex items-center space-x-1.5 shadow-2xl animate-pulse pointer-events-none">
              <Zap className="h-4 w-4 fill-amber-400" />
              <span>2.0x 极速试看中 (松手恢复)</span>
            </div>
          )}

          {/* Screen Lock Overlay & Unlock Button */}
          {isScreenLocked && (
            <div
              onClick={(e) => e.stopPropagation()}
              className="absolute inset-0 z-40 flex items-center justify-end p-6 pointer-events-auto bg-black/25"
            >
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  setIsScreenLocked(false);
                  info('屏幕已解锁');
                }}
                className="p-3.5 rounded-full bg-slate-950/85 hover:bg-black text-amber-400 hover:text-amber-300 border border-amber-400/40 backdrop-blur-md shadow-2xl transition transform hover:scale-110 cursor-pointer animate-in fade-in flex items-center space-x-1.5"
                title="点击解除屏幕锁定"
              >
                <Lock className="w-5 h-5 animate-pulse" />
                <span className="text-xs font-semibold pr-1">解锁屏幕</span>
              </button>
            </div>
          )}

          {/* Buffer Stall Watchdog: 1-Click Smooth Failover Banner */}
          {bufferStallWarning && nextAlternativeSource && onSwitchSource && !isScreenLocked && (
            <div className="absolute top-4 right-4 z-30 bg-slate-950/90 border border-amber-500/50 backdrop-blur-md rounded-2xl p-3 shadow-2xl flex items-center space-x-3 text-xs animate-in slide-in-from-top duration-200 pointer-events-auto">
              <AlertCircle className="w-4 h-4 text-amber-400 shrink-0 animate-pulse" />
              <div className="space-y-0.5 min-w-0">
                <div className="font-semibold text-white">当前线路缓冲缓慢</div>
                <div className="text-[11px] text-slate-300 truncate">
                  备用线路: <span className="text-amber-300 font-medium">{nextAlternativeSource.sourceName}</span>
                </div>
              </div>
              <button
                type="button"
                onClick={async () => {
                  setBufferStallWarning(false);
                  try {
                    await onSwitchSource(nextAlternativeSource);
                    success(`已平滑切换至线路: ${nextAlternativeSource.sourceName}`);
                  } catch (_) {}
                }}
                className="px-3 py-1 rounded-xl bg-amber-500 hover:bg-amber-400 text-slate-950 font-bold text-xs shadow-md transition cursor-pointer shrink-0"
              >
                一键切源
              </button>
              <button
                type="button"
                onClick={() => setBufferStallWarning(false)}
                className="p-1 text-slate-400 hover:text-white cursor-pointer"
                title="忽略"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            </div>
          )}

          {/* Mobile Gestures HUD Badge */}
          {hudInfo && (
            <div className="absolute top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2 pointer-events-none bg-black/80 backdrop-blur-md px-5 py-3 rounded-2xl text-white font-medium text-sm border border-slate-700/80 flex items-center space-x-2.5 z-20 shadow-2xl animate-in fade-in zoom-in-95 duration-100">
              {hudInfo.icon === 'seek-fwd' && <FastForward className="h-5 w-5 text-indigo-400" />}
              {hudInfo.icon === 'seek-bwd' && <Rewind className="h-5 w-5 text-indigo-400" />}
              {hudInfo.icon === 'volume' && <Volume2 className="h-5 w-5 text-emerald-400" />}
              {hudInfo.icon === 'mute' && <VolumeX className="h-5 w-5 text-rose-400" />}
              {hudInfo.icon === 'play' && <Play className="h-5 w-5 text-indigo-400 fill-current" />}
              {hudInfo.icon === 'pause' && <Pause className="h-5 w-5 text-amber-400 fill-current" />}
              {hudInfo.icon === 'brightness' && <Sun className="h-5 w-5 text-amber-400" />}
              {hudInfo.icon === 'speed' && <Gauge className="h-5 w-5 text-indigo-400" />}
              <span className="font-mono tracking-wide">{hudInfo.text}</span>
            </div>
          )}

          {error && (
            <div className="absolute inset-0 bg-black/90 flex flex-col items-center justify-center p-6 text-center z-10 space-y-3">
              <AlertCircle className="h-10 w-10 text-rose-500" />
              <p className="text-sm text-slate-200 max-w-md">{error}</p>
              <div className="flex flex-wrap items-center justify-center gap-2.5 pt-1">
                <button
                  onClick={() => {
                    setError(null);
                    // Bumping the reload key re-runs the stream-loading effect even for
                    // the same episode URL, so the player is actually re-created.
                    setStreamReloadKey((key) => key + 1);
                  }}
                  className="flex items-center space-x-1.5 text-xs bg-slate-800 hover:bg-slate-700 px-3.5 py-2 rounded-xl border border-slate-700 text-white transition cursor-pointer"
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                  <span>重试本源</span>
                </button>
                {nextAlternativeSource && onSwitchSource && (
                  <button
                    disabled={switchingSource}
                    onClick={async () => {
                      setError(null);
                      setSwitchingSource(true);
                      try {
                        await onSwitchSource(nextAlternativeSource);
                        success(`已为您平滑切换至聚合源: ${nextAlternativeSource.sourceName}`);
                      } catch (err) {
                        setError('切换聚合源失败，请重试');
                      } finally {
                        setSwitchingSource(false);
                      }
                    }}
                    className="flex items-center space-x-1.5 text-xs bg-indigo-600 hover:bg-indigo-500 px-4 py-2 rounded-xl font-medium text-white shadow-md shadow-indigo-600/30 transition cursor-pointer"
                  >
                    <Layers className="h-3.5 w-3.5" />
                    <span>一键换源 [{nextAlternativeSource.sourceName}]</span>
                  </button>
                )}
              </div>
            </div>
          )}

          {/* Next Episode Auto-advance Countdown Banner */}
          {nextEpCountdown !== null && currentEpIdx < (activePlaylist?.episodes?.length || 0) - 1 && (
            <div className="absolute bottom-16 right-5 z-30 bg-slate-900/95 border border-indigo-500/70 backdrop-blur-md rounded-2xl p-4 shadow-2xl text-white max-w-xs animate-in fade-in slide-in-from-bottom-2 duration-200">
              <div className="flex items-center justify-between space-x-3 mb-1.5">
                <span className="text-xs font-semibold text-indigo-400 flex items-center space-x-1.5">
                  <Play className="h-3.5 w-3.5 fill-indigo-400" />
                  <span>即将自动播放下一集</span>
                </span>
                <span className="text-xs font-bold px-2 py-0.5 rounded-full bg-indigo-600 text-white animate-pulse">
                  {nextEpCountdown}s
                </span>
              </div>
              <p className="text-sm font-medium text-slate-200 truncate mb-3" title={activePlaylist?.episodes?.[currentEpIdx + 1]?.name}>
                {activePlaylist?.episodes?.[currentEpIdx + 1]?.name}
              </p>
              <div className="flex items-center space-x-2">
                <button
                  type="button"
                  onClick={proceedToNextEpisodeImmediately}
                  className="flex-1 py-1.5 px-3 bg-indigo-600 hover:bg-indigo-500 rounded-xl text-xs font-semibold text-white transition flex items-center justify-center space-x-1 shadow-sm cursor-pointer"
                >
                  <Play className="h-3 w-3 fill-current" />
                  <span>立即播放</span>
                </button>
                <button
                  type="button"
                  onClick={cancelNextEpCountdown}
                  className="py-1.5 px-3 bg-slate-800 hover:bg-slate-700 rounded-xl text-xs text-slate-400 hover:text-slate-200 transition cursor-pointer"
                >
                  取消
                </button>
              </div>
            </div>
          )}

          {/* In-Player Floating Episode Drawer (For Fullscreen & Immersive Mode) */}
          {showEpisodeDrawer && activePlaylist && (
            <div className="absolute top-0 right-0 bottom-0 w-64 sm:w-80 bg-slate-950/95 backdrop-blur-xl border-l border-slate-800/90 z-40 p-4 flex flex-col shadow-2xl animate-in slide-in-from-right duration-200">
              <div className="flex items-center justify-between pb-3 border-b border-slate-800 shrink-0">
                <div className="flex items-center space-x-2">
                  <Tv className="h-4 w-4 text-indigo-400" />
                  <span className="font-bold text-sm text-white">剧集选集</span>
                  <span className="text-xs text-slate-400">({activePlaylist.episodes?.length || 0} 集)</span>
                </div>
                <div className="flex items-center space-x-1.5">
                  <button
                    type="button"
                    onClick={toggleEpisodeSort}
                    className="flex items-center space-x-1 px-2 py-0.5 rounded-lg text-xs bg-slate-900 border border-slate-700/80 hover:border-indigo-500/60 text-slate-300 hover:text-white transition cursor-pointer"
                    title={episodeSortReversed ? '切换为正序排列' : '切换为倒序排列'}
                  >
                    <ArrowUpDown className="h-3 w-3 text-indigo-400" />
                    <span>{episodeSortReversed ? '倒序' : '正序'}</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setShowEpisodeDrawer(false)}
                    className="p-1 rounded-lg text-slate-400 hover:text-white hover:bg-slate-800 transition cursor-pointer"
                    title="关闭选集浮层 (ESC 或 E)"
                  >
                    <X className="h-4 w-4" />
                  </button>
                </div>
              </div>

              {/* Episode chunks quick bar in drawer if > 20 episodes */}
              {episodeChunks.length > 0 && (
                <div className="flex items-center space-x-1 overflow-x-auto py-2 border-b border-slate-800/80 shrink-0 scrollbar-thin">
                  <button
                    type="button"
                    onClick={() => setActiveEpisodeChunk(-1)}
                    className={`px-2 py-0.5 rounded text-[11px] font-mono shrink-0 transition cursor-pointer ${
                      activeEpisodeChunk === -1
                        ? 'bg-indigo-600 text-white font-medium'
                        : 'bg-slate-900/90 text-slate-400 hover:text-white'
                    }`}
                  >
                    全部
                  </button>
                  {episodeChunks.map((chunk) => {
                    const isChunkActive = activeEpisodeChunk === chunk.chunkIdx;
                    const containsPlaying = currentEpIdx + 1 >= chunk.start && currentEpIdx + 1 <= chunk.end;
                    return (
                      <button
                        key={chunk.chunkIdx}
                        type="button"
                        onClick={() => setActiveEpisodeChunk(chunk.chunkIdx)}
                        className={`px-2 py-0.5 rounded text-[11px] font-mono shrink-0 transition cursor-pointer relative ${
                          isChunkActive
                            ? 'bg-indigo-600 text-white font-medium'
                            : 'bg-slate-900/90 text-slate-400 hover:text-white'
                        }`}
                      >
                        {chunk.label}
                        {containsPlaying && !isChunkActive && (
                          <span className="w-1.5 h-1.5 rounded-full bg-indigo-400 absolute top-0.5 right-0.5 animate-pulse" />
                        )}
                      </button>
                    );
                  })}
                </div>
              )}

              <div className="flex-1 overflow-y-auto pt-3 space-y-1.5 pr-1">
                {filteredEpisodes.map(({ ep, originalIdx }) => {
                  const isCurrent = originalIdx === currentEpIdx;
                  return (
                    <button
                      key={originalIdx}
                      ref={isCurrent ? drawerActiveEpRef : null}
                      type="button"
                      onClick={() => {
                        setCurrentEpIdx(originalIdx);
                        setShowEpisodeDrawer(false);
                      }}
                      className={`w-full text-left px-3 py-2 rounded-xl text-xs transition cursor-pointer flex items-center justify-between border ${
                        isCurrent
                          ? 'bg-indigo-600/35 border-indigo-500/70 text-white font-semibold shadow-sm'
                          : 'bg-slate-900/60 border-slate-800 hover:bg-slate-800 text-slate-300 hover:text-white'
                      }`}
                    >
                      <div className="flex items-center space-x-2 truncate">
                        {isCurrent ? (
                          <Play className="h-3 w-3 text-indigo-400 fill-indigo-400 shrink-0" />
                        ) : (
                          <span className="text-[10px] text-slate-500 w-4 text-center shrink-0">{originalIdx + 1}</span>
                        )}
                        <span className="truncate">{ep.name}</span>
                      </div>
                      {isCurrent && (
                        <span className="text-[10px] text-indigo-300 font-mono ml-2 shrink-0">当前播放</span>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          )}
        </div>

        {/* Quick Video Controls Bar */}
        <div className="flex items-center justify-between px-5 py-2.5 bg-slate-950/70 border-b border-slate-800 text-xs text-slate-400">
          <div className="flex items-center space-x-2">
            <button
              onClick={handlePrevEp}
              disabled={currentEpIdx <= 0}
              className={`flex items-center space-x-1 px-2.5 py-1 rounded-md bg-slate-800 text-slate-200 transition ${
                currentEpIdx <= 0 ? 'opacity-40 cursor-not-allowed' : 'hover:bg-slate-700'
              }`}
            >
              <SkipBack className="h-3.5 w-3.5" />
              <span>上一集</span>
            </button>

            <button
              onClick={handleNextEp}
              disabled={currentEpIdx >= (activePlaylist?.episodes?.length || 1) - 1}
              className={`flex items-center space-x-1 px-2.5 py-1 rounded-md bg-slate-800 text-slate-200 transition ${
                currentEpIdx >= (activePlaylist?.episodes?.length || 1) - 1 ? 'opacity-40 cursor-not-allowed' : 'hover:bg-slate-700'
              }`}
            >
              <span>下一集</span>
              <SkipForward className="h-3.5 w-3.5" />
            </button>

            {/* Episode Drawer Toggle */}
            <button
              type="button"
              onClick={() => setShowEpisodeDrawer((prev) => !prev)}
              className={`flex items-center space-x-1 px-2.5 py-1 rounded-md transition cursor-pointer ${
                showEpisodeDrawer
                  ? 'bg-indigo-600 text-white font-medium shadow-sm'
                  : 'bg-slate-800 text-slate-300 hover:bg-slate-700 hover:text-white'
              }`}
              title="切换全屏/沉浸式选集抽屉 (快捷键: E)"
            >
              <Tv className="h-3.5 w-3.5 text-indigo-400" />
              <span>选集</span>
            </button>

            {/* Auto-play next episode toggle */}
            <button
              type="button"
              onClick={toggleAutoPlayNext}
              className={`flex items-center space-x-1 px-2.5 py-1 rounded-md transition cursor-pointer ${
                autoPlayNext
                  ? 'bg-indigo-600/30 text-indigo-300 border border-indigo-500/40 hover:bg-indigo-600/50'
                  : 'bg-slate-800 text-slate-400 hover:bg-slate-700 hover:text-slate-200'
              }`}
              title={`剧集自动连播: ${autoPlayNext ? '已开启 (本集完自动播放下一集)' : '已关闭'} (快捷键: A)`}
            >
              <RefreshCw className={`h-3 w-3 ${autoPlayNext ? 'text-indigo-400' : ''}`} />
              <span>连播 {autoPlayNext ? '开' : '关'}</span>
            </button>

            <div className="flex items-center rounded-md bg-slate-800/80 border border-slate-700/60 overflow-hidden">
              <button
                onClick={handleSkipIntro}
                className="flex items-center space-x-1 px-2 py-1 hover:bg-indigo-600/30 text-slate-300 hover:text-indigo-300 transition cursor-pointer"
                title={`跳过片头 (+${skipIntroSec}秒，快捷键: Shift + →)`}
              >
                <FastForward className="h-3 w-3 text-indigo-400" />
                <span className="text-[11px]">+{skipIntroSec}s 跳片头</span>
              </button>
              <button
                onClick={cycleSkipIntroSec}
                className="px-1.5 py-1 text-[10px] text-slate-400 hover:text-white hover:bg-slate-700 border-l border-slate-700/60 transition cursor-pointer"
                title="切换跳片头时长 (30s / 60s / 90s / 120s)"
              >
                ⚙
              </button>
            </div>
          </div>

          {/* Speed & PiP & Fullscreen Selector */}
          <div className="flex items-center space-x-1.5">
            <Gauge className="h-3.5 w-3.5 text-slate-500" />
            <span>倍速:</span>
            {PLAYBACK_RATES.map((rate) => (
              <button
                key={rate}
                onClick={() => handleRateChange(rate)}
                className={`px-2 py-0.5 rounded text-[11px] font-medium transition ${
                  playbackRate === rate
                    ? 'bg-indigo-600 text-white'
                    : 'bg-slate-800/80 text-slate-400 hover:text-white'
                }`}
              >
                {rate}x
              </button>
            ))}
            {/* Aspect Ratio Toggle */}
            <button
              onClick={cycleAspectRatio}
              className="ml-1 flex items-center space-x-1 px-2 py-0.5 rounded text-[11px] font-medium bg-slate-800/80 hover:bg-slate-700 text-slate-300 hover:text-white border border-slate-700/60 transition cursor-pointer"
              title={`画面比例: ${ASPECT_RATIO_OPTIONS.find((o) => o.id === aspectRatio)?.title} (快捷键: R)`}
            >
              <Tv className="h-3 w-3 text-indigo-400" />
              <span>{ASPECT_RATIO_OPTIONS.find((o) => o.id === aspectRatio)?.label}</span>
            </button>

            {/* Quality Level Selector (when multi-bitrate streams present) */}
            {availableLevels.length > 0 && (
              <div className="relative">
                <button
                  onClick={() => setShowLevelMenu((prev) => !prev)}
                  className="flex items-center space-x-1 px-2 py-0.5 rounded text-[11px] font-medium bg-slate-800/80 hover:bg-slate-700 text-slate-300 hover:text-white border border-slate-700/60 transition cursor-pointer"
                  title="切换清晰度"
                >
                  <Sliders className="h-3 w-3 text-indigo-400" />
                  <span>
                    {currentLevel === -1
                      ? '自动画质'
                      : availableLevels.find((l) => l.id === currentLevel)?.label || '清晰度'}
                  </span>
                </button>
                {showLevelMenu && (
                  <div className="absolute bottom-full right-0 mb-1.5 bg-slate-900 border border-slate-700 rounded-xl shadow-2xl py-1 z-30 min-w-[105px]">
                    <button
                      onClick={() => handleLevelChange(-1)}
                      className={`w-full text-left px-3 py-1.5 text-xs transition cursor-pointer flex items-center justify-between ${
                        currentLevel === -1
                          ? 'bg-indigo-600/30 text-indigo-300 font-semibold'
                          : 'text-slate-300 hover:bg-slate-800'
                      }`}
                    >
                      <span>自动 (Auto)</span>
                    </button>
                    {availableLevels.map((lvl) => (
                      <button
                        key={lvl.id}
                        onClick={() => handleLevelChange(lvl.id)}
                        className={`w-full text-left px-3 py-1.5 text-xs transition cursor-pointer flex items-center justify-between ${
                          currentLevel === lvl.id
                            ? 'bg-indigo-600/30 text-indigo-300 font-semibold'
                            : 'text-slate-300 hover:bg-slate-800'
                        }`}
                      >
                        <span>{lvl.label}</span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}

            {/* Audio Track Selector (when multi-track streams present) */}
            {availableAudioTracks.length > 1 && (
              <div className="relative">
                <button
                  onClick={() => setShowAudioMenu((prev) => !prev)}
                  className="flex items-center space-x-1 px-2 py-0.5 rounded text-[11px] font-medium bg-slate-800/80 hover:bg-slate-700 text-slate-300 hover:text-white border border-slate-700/60 transition cursor-pointer"
                  title="切换音频轨道 / 语言"
                >
                  <Languages className="h-3 w-3 text-indigo-400" />
                  <span>
                    {availableAudioTracks.find((t) => t.id === currentAudioTrack)?.name || '音轨'}
                  </span>
                </button>
                {showAudioMenu && (
                  <div className="absolute bottom-full right-0 mb-1.5 bg-slate-900 border border-slate-700 rounded-xl shadow-2xl py-1 z-30 min-w-[110px]">
                    {availableAudioTracks.map((t) => (
                      <button
                        key={t.id}
                        onClick={() => handleAudioTrackChange(t.id)}
                        className={`w-full text-left px-3 py-1.5 text-xs transition cursor-pointer flex items-center justify-between ${
                          currentAudioTrack === t.id
                            ? 'bg-indigo-600/30 text-indigo-300 font-semibold'
                            : 'text-slate-300 hover:bg-slate-800'
                        }`}
                      >
                        <span>{t.name}</span>
                        {t.lang && <span className="text-[10px] text-slate-500 font-mono ml-2">{t.lang}</span>}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}

            {/* Audio Boost (100% -> 150% -> 200% -> 300%) */}
            <button
              onClick={cycleAudioGain}
              className={`flex items-center space-x-1 px-2 py-0.5 rounded text-[11px] font-medium border transition cursor-pointer ${
                audioGainMultiplier > 1.0
                  ? 'bg-emerald-600/30 border-emerald-500/50 text-emerald-300 font-bold'
                  : 'bg-slate-800/80 border-slate-700/60 text-slate-300 hover:text-white hover:bg-slate-700'
              }`}
              title="弱音源增强器 (快捷键: B，循环 100% / 150% / 200% / 300%)"
            >
              <Volume1 className={`h-3 w-3 ${audioGainMultiplier > 1.0 ? 'text-emerald-400' : 'text-slate-400'}`} />
              <span>{Math.round(audioGainMultiplier * 100)}%</span>
            </button>

            {/* Subtitle Selector */}
            <div className="relative">
              <button
                onClick={() => setShowSubtitleMenu((prev) => !prev)}
                className={`flex items-center space-x-1 px-2 py-0.5 rounded text-[11px] font-medium border transition cursor-pointer ${
                  currentSubtitle !== -1
                    ? 'bg-indigo-600/30 text-indigo-300 border-indigo-500/50'
                    : 'bg-slate-800/80 hover:bg-slate-700 text-slate-300 hover:text-white border-slate-700/60'
                }`}
                title="选择字幕或导入本地字幕 (.srt / .vtt)"
              >
                <Subtitles className="h-3 w-3 text-indigo-400" />
                <span>
                  {currentSubtitle === -1
                    ? '字幕'
                    : currentSubtitle === -2
                    ? customSubtitleName ? (customSubtitleName.length > 8 ? customSubtitleName.slice(0, 8) + '...' : customSubtitleName) : '外挂'
                    : availableSubtitles.find((t) => t.id === currentSubtitle)?.name || '字幕'}
                </span>
              </button>
              {showSubtitleMenu && (
                <div className="absolute bottom-full right-0 mb-1.5 bg-slate-900 border border-slate-700 rounded-xl shadow-2xl py-1 z-30 min-w-[140px]">
                  <div className="px-3 py-1 text-[10px] text-slate-400 font-semibold border-b border-slate-800 uppercase">
                    字幕轨设置
                  </div>
                  <button
                    onClick={() => handleSubtitleChange(-1)}
                    className={`w-full text-left px-3 py-1.5 text-xs transition cursor-pointer flex items-center justify-between ${
                      currentSubtitle === -1
                        ? 'bg-indigo-600/30 text-indigo-300 font-semibold'
                        : 'text-slate-300 hover:bg-slate-800'
                    }`}
                  >
                    <span>关闭字幕</span>
                  </button>
                  {availableSubtitles.map((t) => (
                    <button
                      key={t.id}
                      onClick={() => handleSubtitleChange(t.id)}
                      className={`w-full text-left px-3 py-1.5 text-xs transition cursor-pointer flex items-center justify-between ${
                        currentSubtitle === t.id
                          ? 'bg-indigo-600/30 text-indigo-300 font-semibold'
                          : 'text-slate-300 hover:bg-slate-800'
                      }`}
                    >
                      <span className="truncate max-w-[120px]">{t.name}</span>
                      {t.lang && <span className="text-[10px] text-slate-500 font-mono ml-1">{t.lang}</span>}
                    </button>
                  ))}
                  {customSubtitleName && (
                    <button
                      onClick={() => handleSubtitleChange(-2)}
                      className={`w-full text-left px-3 py-1.5 text-xs transition cursor-pointer flex items-center justify-between ${
                        currentSubtitle === -2
                          ? 'bg-indigo-600/30 text-indigo-300 font-semibold'
                          : 'text-slate-300 hover:bg-slate-800'
                      }`}
                    >
                      <span className="truncate max-w-[120px]">{customSubtitleName}</span>
                      <span className="text-[10px] text-indigo-400 font-mono ml-1">外挂</span>
                    </button>
                  )}

                  {/* Subtitle timing offset adjustment */}
                  {currentSubtitle !== -1 && (
                    <div className="border-t border-slate-800 mt-1 pt-1.5 px-3 pb-1">
                      <div className="flex items-center justify-between text-[10px] text-slate-400 mb-1">
                        <span>时间轴校准:</span>
                        <span className="font-mono text-indigo-400 font-semibold">
                          {subtitleOffset > 0 ? `+${subtitleOffset.toFixed(1)}s` : subtitleOffset < 0 ? `${subtitleOffset.toFixed(1)}s` : '同步 (0s)'}
                        </span>
                      </div>
                      <div className="grid grid-cols-4 gap-1">
                        <button
                          type="button"
                          onClick={() => applySubtitleOffset(subtitleOffset - 0.5)}
                          className="px-1 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 text-[10px] font-mono text-center transition cursor-pointer"
                          title="字幕延后 0.5s"
                        >
                          -0.5s
                        </button>
                        <button
                          type="button"
                          onClick={() => applySubtitleOffset(0)}
                          className="px-1 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-400 hover:text-white text-[10px] text-center transition cursor-pointer"
                          title="重置为 0s 同步"
                        >
                          重置
                        </button>
                        <button
                          type="button"
                          onClick={() => applySubtitleOffset(subtitleOffset + 0.5)}
                          className="px-1 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 text-[10px] font-mono text-center transition cursor-pointer"
                          title="字幕提前 0.5s"
                        >
                          +0.5s
                        </button>
                        <button
                          type="button"
                          onClick={() => applySubtitleOffset(subtitleOffset + 1.0)}
                          className="px-1 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-300 text-[10px] font-mono text-center transition cursor-pointer"
                          title="字幕提前 1.0s"
                        >
                          +1.0s
                        </button>
                      </div>
                    </div>
                  )}

                  <div className="border-t border-slate-800 mt-1 pt-1">
                    <button
                      onClick={() => {
                        subFileInputRef.current?.click();
                      }}
                      className="w-full text-left px-3 py-1.5 text-xs text-indigo-400 hover:bg-indigo-600/20 transition cursor-pointer flex items-center space-x-1"
                    >
                      <span>+ 导入本地字幕 (.srt/.vtt)</span>
                    </button>
                  </div>
                </div>
              )}
            </div>

            <input
              type="file"
              ref={subFileInputRef}
              accept=".srt,.vtt"
              className="hidden"
              onChange={(e) => {
                if (e.target.files && e.target.files[0]) {
                  handleCustomSubtitleFile(e.target.files[0]);
                  e.target.value = '';
                }
              }}
            />

            <button
              onClick={handleCaptureSnapshot}
              className="ml-1 p-1 text-slate-400 hover:text-indigo-300 transition cursor-pointer"
              title="高清画面截屏并复制/下载 (快捷键: S)"
            >
              <Camera className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={handleTogglePiP}
              className="p-1 text-slate-400 hover:text-white transition cursor-pointer"
              title="画中画悬浮窗 (快捷键: P)"
            >
              <PictureInPicture2 className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={() => {
                setIsScreenLocked(true);
                info('屏幕防误触已锁定，点击右侧黄色锁图标即可解锁');
              }}
              className="p-1 text-slate-400 hover:text-amber-400 transition cursor-pointer"
              title="锁定屏幕（防止误触手势与控制栏）"
            >
              <Unlock className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={handleFullscreen}
              className="p-1 text-slate-400 hover:text-white transition cursor-pointer"
              title="全屏播放 (快捷键: F)"
            >
              <Maximize2 className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={() => setShowHelpModal(true)}
              className="p-1 text-slate-400 hover:text-indigo-300 transition cursor-pointer"
              title="播放器键盘快捷键速查 (快捷键: ? 或 H)"
            >
              <HelpCircle className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </div>

      {/* Right Column: Playlists, Sources and Episodes Selector */}
      <div
        className={`flex flex-col min-h-0 ${
          isMaximized
            ? 'lg:w-[380px] xl:w-[420px] bg-slate-900/95 border-t lg:border-t-0 lg:border-l border-slate-800 p-3.5 shrink-0 lg:h-full space-y-3 overflow-y-auto lg:overflow-hidden'
            : 'p-5 flex-1 space-y-4 overflow-y-auto'
        }`}
      >
          {/* Multiple Sources Selector */}
          {uniqueSources && uniqueSources.length > 1 && (
            <div className="bg-slate-950/60 rounded-xl border border-slate-800/80 p-3 shrink-0 space-y-2">
              <div className="flex items-center justify-between">
                <div className="flex items-center space-x-2">
                  <Radio className="h-3.5 w-3.5 text-indigo-400 shrink-0" />
                  <span className="text-xs font-semibold text-slate-200">聚合片源</span>
                  <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-slate-800 text-slate-400 font-mono">
                    {uniqueSources.length} 个源
                  </span>
                </div>
                <div className="flex items-center space-x-1.5 text-[11px] text-slate-400">
                  <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 inline-block animate-pulse" />
                  <span className="text-slate-400 truncate max-w-[120px]">{detail.sourceName}</span>
                </div>
              </div>

              <div
                className={`grid gap-1.5 ${
                  isMaximized
                    ? 'grid-cols-2 max-h-28 overflow-y-auto scrollbar-thin'
                    : 'grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6 max-h-36 overflow-y-auto scrollbar-thin'
                }`}
              >
                {uniqueSources.map((s, idx) => {
                  const isCurrent =
                    (s.sourceId === detail.sourceId && String(s.vodId) === String(detail.vodId)) ||
                    (s.sourceId === detail.sourceId && (!detail.vodId || !s.vodId)) ||
                    (s.sourceName === detail.sourceName && String(s.vodId) === String(detail.vodId));
                  const isSwitchingThis = switchingSource && switchingSourceId === s.sourceId;
                  return (
                    <button
                      key={`${s.sourceId}_${s.vodId}_${idx}`}
                      disabled={isCurrent || switchingSource}
                      onClick={() => handleSwitchSource(s)}
                      className={`px-2.5 py-1.5 rounded-lg text-left transition cursor-pointer flex flex-col justify-between border relative overflow-hidden group ${
                        isCurrent
                          ? 'bg-gradient-to-r from-indigo-600 to-indigo-700 border-indigo-400 text-white shadow-sm shadow-indigo-600/30'
                          : 'bg-slate-900/80 border-slate-800/80 text-slate-300 hover:bg-slate-800 hover:border-slate-700 hover:text-white'
                      }`}
                      title={`${s.sourceName} ${s.vodRemarks || ''} (${s.latencyMs ? s.latencyMs + 'ms' : '未知延迟'})`}
                    >
                      <div className="flex items-center justify-between w-full">
                        <span className="text-xs font-medium truncate">{s.sourceName}</span>
                        {isSwitchingThis ? (
                          <Loader2 className="h-3 w-3 animate-spin text-indigo-300 shrink-0 ml-1" />
                        ) : isCurrent ? (
                          <Check className="h-3 w-3 text-indigo-200 shrink-0 ml-1" />
                        ) : s.sourceId === bestLatencySourceId ? (
                          <span className="text-[9px] px-1 rounded bg-amber-400/20 text-amber-300 font-semibold border border-amber-400/30 shrink-0 ml-1">
                            ⚡优选
                          </span>
                        ) : null}
                      </div>
                      <div className="flex items-center justify-between w-full mt-0.5 text-[10px]">
                        <span className={`truncate max-w-[85px] ${isCurrent ? 'text-indigo-200' : 'text-slate-500'}`}>
                          {s.vodRemarks || '正片'}
                        </span>
                        {typeof s.latencyMs === 'number' && s.latencyMs > 0 ? (
                          <span
                            className={`font-mono shrink-0 ml-1 ${
                              isCurrent
                                ? 'text-white'
                                : s.latencyMs < 300
                                ? 'text-emerald-400'
                                : s.latencyMs < 800
                                ? 'text-amber-400'
                                : 'text-slate-400'
                            }`}
                          >
                            {s.latencyMs}ms
                          </span>
                        ) : (
                          <span className={isCurrent ? 'text-indigo-200' : 'text-slate-500'}>-</span>
                        )}
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {/* Episode Drawer */}
          <EpisodeDrawer
            playlists={detail.playlists || []}
            activePlaylist={activePlaylist}
            currentPlaylistIdx={currentPlaylistIdx}
            onSelectPlaylist={(idx) => {
              setCurrentPlaylistIdx(idx);
              setCurrentEpIdx(0);
            }}
            currentEpIdx={currentEpIdx}
            onSelectEpisode={(idx) => setCurrentEpIdx(idx)}
            episodeSearch={episodeSearch}
            setEpisodeSearch={setEpisodeSearch}
            episodeSortReversed={episodeSortReversed}
            toggleEpisodeSort={toggleEpisodeSort}
            activeEpisodeChunk={activeEpisodeChunk}
            setActiveEpisodeChunk={setActiveEpisodeChunk}
            episodeChunks={episodeChunks}
            filteredEpisodes={filteredEpisodes}
            activeEpRef={activeEpRef}
            isMaximized={isMaximized}
          />
        </div>
      </div>

        {/* Keyboard Shortcuts Hint Bar */}
        <div className="hidden sm:flex items-center justify-between px-5 py-2.5 border-t border-slate-800 bg-slate-950/70 text-[11px] text-slate-400">
          <div className="flex flex-wrap items-center gap-3">
            <span className="text-slate-500 font-medium">键盘快捷键:</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">空格</kbd> 播放/暂停</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">← / →</kbd> 快退/快进 5s</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">Shift + →</kbd> 跳片头 90s</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">[ / ]</kbd> 倍速微调 0.1x</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">A</kbd> 自动连播</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">N</kbd> 下一集</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">↑ / ↓</kbd> 音量调节</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">P</kbd> 画中画</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">F</kbd> 全屏</span>
            <span><kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">M</kbd> 静音</span>
          </div>
          <div className="text-slate-500">按 <kbd className="px-1.5 py-0.5 rounded bg-slate-800 text-slate-300 border border-slate-700 font-mono">Esc</kbd> 关闭</div>
        </div>

        {/* Keyboard Shortcut Help Modal Overlay */}
        <PlayerShortcutsModal show={showHelpModal} onClose={() => setShowHelpModal(false)} />
      </div>
    </div>
  );
};

export default VideoPlayerModal;

