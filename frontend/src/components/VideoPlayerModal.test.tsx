// @vitest-environment jsdom
import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, render, fireEvent, cleanup, waitFor } from '@testing-library/react';
import type { VideoDetail } from '../types';

const hlsMock = vi.hoisted(() => {
  class HlsMock {
    static isSupported = () => true;
    static Events = {
      FRAG_LOADED: 'frag_loaded',
      MANIFEST_PARSED: 'manifest_parsed',
      AUDIO_TRACKS_UPDATED: 'audio_tracks_updated',
      AUDIO_TRACK_SWITCHED: 'audio_track_switched',
      SUBTITLE_TRACKS_UPDATED: 'subtitle_tracks_updated',
      SUBTITLE_TRACK_SWITCH: 'subtitle_track_switch',
      ERROR: 'error',
    };
    static ErrorTypes = { NETWORK_ERROR: 'network_error', MEDIA_ERROR: 'media_error' };

    levels: { height?: number; bitrate?: number }[] = [];
    audioTracks: { name?: string; lang?: string }[] = [];
    subtitleTracks: { name?: string; lang?: string }[] = [];
    currentLevel = -1;
    audioTrack = -1;
    subtitleTrack = -1;
    lastSource = '';
    handlers = new Map<string, Array<(...args: unknown[]) => void>>();

    constructor(_config: unknown) {
      hlsMock.instances.push(this);
    }

    on(event: string, cb: (...args: unknown[]) => void) {
      const list = this.handlers.get(event) ?? [];
      list.push(cb);
      this.handlers.set(event, list);
    }

    loadSource(url: string) {
      this.lastSource = url;
    }

    attachMedia(_video: HTMLMediaElement) {}
    destroy() {}
    startLoad() {}
    recoverMediaError() {}
  }
  const instances: HlsMock[] = [];
  return { HlsMock, instances };
});

vi.mock('hls.js', () => ({ default: hlsMock.HlsMock }));

type HistoryEntry = { episodeName: string; progressSeconds: number };

const apiMock = vi.hoisted(() => ({
  getVideoWatchHistory: vi.fn(async (): Promise<HistoryEntry[]> => []),
  saveWatchHistory: vi.fn(async () => undefined),
}));
vi.mock('../services/api', () => ({ api: apiMock }));

vi.mock('./Toast', () => ({
  useToast: () => ({ info: vi.fn(), success: vi.fn(), error: vi.fn() }),
}));

import { createMemoryStorage } from '../test/memoryStorage';
import { watchProgressKey } from '../utils/watchProgress';
import { VideoPlayerModal } from './VideoPlayerModal';

const memoryStorage = createMemoryStorage();
const fetchMock = vi.fn(async () => ({ ok: true, json: async () => ({}) }));

const detail: VideoDetail = {
  sourceId: 's1',
  sourceName: '测试源',
  vodId: 'v1',
  vodName: '测试剧',
  typeName: '电视剧',
  vodPic: '',
  vodActor: '',
  vodRemarks: '',
  vodYear: '2026',
  vodArea: '',
  vodContent: '',
  playlists: [
    {
      from: 's1',
      playerName: '线路1',
      episodes: [
        { name: '第1集', url: 'https://cdn.example.com/t/1.m3u8' },
        { name: '第2集', url: 'https://cdn.example.com/t/2.m3u8' },
      ],
    },
  ],
};

function getVideo(container: HTMLElement): HTMLVideoElement {
  const video = container.querySelector('video');
  if (!video) throw new Error('video element not rendered');
  return video as HTMLVideoElement;
}

describe('VideoPlayerModal interactions', () => {
  beforeEach(() => {
    hlsMock.instances.length = 0;
    memoryStorage.clear();
    memoryStorage.setItem('zy_auth_user', JSON.stringify({ id: 'alice' }));
    memoryStorage.setItem('zy_auth_token', 'alice-token');
    vi.stubGlobal('localStorage', memoryStorage);
    vi.stubGlobal('fetch', fetchMock);
    Object.defineProperty(HTMLMediaElement.prototype, 'play', {
      configurable: true,
      writable: true,
      value: vi.fn(() => Promise.resolve()),
    });
    Object.defineProperty(HTMLMediaElement.prototype, 'pause', {
      configurable: true,
      writable: true,
      value: vi.fn(),
    });
    Object.defineProperty(HTMLMediaElement.prototype, 'load', {
      configurable: true,
      writable: true,
      value: vi.fn(),
    });
    Object.defineProperty(Element.prototype, 'scrollIntoView', {
      configurable: true,
      writable: true,
      value: vi.fn(),
    });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it('initializes HLS for the current episode and closes on Escape', async () => {
    const onClose = vi.fn();
    render(<VideoPlayerModal userId="alice" detail={detail} onClose={onClose} />);

    await waitFor(() => expect(hlsMock.instances.length).toBe(1));
    expect(hlsMock.instances[0].lastSource).toBe('https://cdn.example.com/t/1.m3u8');

    fireEvent.keyDown(window, { key: 'Escape', code: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('toggles playback with Space and mute with M', async () => {
    render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    await waitFor(() => expect(hlsMock.instances.length).toBe(1));
    const video = getVideo(document.body);

    fireEvent.keyDown(window, { key: ' ', code: 'Space' });
    expect(video.play).toHaveBeenCalled();

    fireEvent.keyDown(window, { key: 'm', code: 'KeyM' });
    expect(video.muted).toBe(true);
    fireEvent.keyDown(window, { key: 'm', code: 'KeyM' });
    expect(video.muted).toBe(false);
  });

  it('advances to the next episode with N', async () => {
    render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    await waitFor(() => expect(hlsMock.instances.length).toBe(1));

    fireEvent.keyDown(window, { key: 'n', code: 'KeyN' });

    await waitFor(() => expect(hlsMock.instances.length).toBe(2));
    expect(hlsMock.instances[1].lastSource).toBe('https://cdn.example.com/t/2.m3u8');
  });

  it('lets viewers browse other episode groups and follows playback across a boundary', () => {
    const episodes = Array.from({ length: 41 }, (_, index) => ({
      name: `第${index + 1}集`,
      url: `https://cdn.example.com/${index + 1}.m3u8`,
    }));
    const series = { ...detail, playlists: [{ ...detail.playlists[0], episodes }] };
    const view = render(<VideoPlayerModal detail={series} onClose={vi.fn()} />);
    fireEvent.click(view.getByText('21-40集'));
    fireEvent.click(view.getByTitle('第40集'));
    expect(hlsMock.instances[1].lastSource).toBe(episodes[39].url);
    fireEvent.keyDown(window, { key: 'n', code: 'KeyN' });
    expect(view.getByTitle('第41集')).toBeTruthy();
    expect(view.queryByTitle('第39集')).toBeNull();
  });

  it('resumes guests locally without reading another account or sending cloud requests', async () => {
    memoryStorage.clear();
    memoryStorage.setItem('zy_prog_v1_第1集', '56');
    memoryStorage.setItem(watchProgressKey('alice', detail.vodName, '第1集'), '84');
    const key = watchProgressKey(undefined, detail.vodName, '第1集');
    memoryStorage.setItem(key, '18');
    const view = render(<VideoPlayerModal detail={detail} onClose={vi.fn()} />);
    await act(async () => hlsMock.instances[0].handlers.get('manifest_parsed')?.forEach(fn => fn()));
    const video = getVideo(view.container);
    expect(video.currentTime).toBe(18);
    video.currentTime = 37;
    fireEvent.timeUpdate(video);
    view.unmount();
    expect(memoryStorage.getItem(key)).toBe('37');
    expect(apiMock.getVideoWatchHistory).not.toHaveBeenCalled();
    expect(apiMock.saveWatchHistory).not.toHaveBeenCalled();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('keeps an existing guest resume point after upgrading progress storage keys', async () => {
    memoryStorage.clear();
    memoryStorage.setItem('zy_prog_title_测试剧_第1集', '56');
    const view = render(<VideoPlayerModal detail={detail} onClose={vi.fn()} />);
    await act(async () => hlsMock.instances[0].handlers.get('manifest_parsed')?.forEach(fn => fn()));
    expect(getVideo(view.container).currentTime).toBe(56);
    expect(apiMock.getVideoWatchHistory).not.toHaveBeenCalled();
  });

  it('does not submit the old position under a replacement account during cleanup', () => {
    const view = render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    getVideo(view.container).currentTime = 37;
    memoryStorage.setItem('zy_auth_user', JSON.stringify({ id: 'bob' }));
    memoryStorage.setItem('zy_auth_token', 'bob-token');
    view.unmount();
    expect(fetchMock).not.toHaveBeenCalled();
    expect(memoryStorage.getItem(watchProgressKey('alice', detail.vodName, '第1集'))).toBe('37');
    expect(memoryStorage.getItem(watchProgressKey('bob', detail.vodName, '第1集'))).toBeNull();
  });

  it('flushes the old episode before HLS clears its position', () => {
    const view = render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    const video = getVideo(view.container);
    video.currentTime = 41;
    hlsMock.instances[0].destroy = () => { video.currentTime = 0; };
    fireEvent.keyDown(window, { key: 'n', code: 'KeyN' });
    expect(memoryStorage.getItem(watchProgressKey('alice', detail.vodName, '第1集'))).toBe('41');
    expect(memoryStorage.getItem(watchProgressKey('alice', detail.vodName, '第2集'))).toBeNull();
    expect(fetchMock).toHaveBeenCalledWith('/api/history', expect.objectContaining({
      body: expect.stringContaining('"episodeName":"第1集"'),
    }));
  });

  it('saves the final position before the player is removed', () => {
    const view = render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    getVideo(view.container).currentTime = 47;
    view.unmount();
    expect(memoryStorage.getItem(watchProgressKey('alice', detail.vodName, '第1集'))).toBe('47');
    expect(fetchMock).toHaveBeenCalledWith('/api/history', expect.objectContaining({
      body: expect.stringContaining('"progressSeconds":47'),
    }));
  });

  it('ignores late history from the previous episode after restoring the next one', async () => {
    let finishFirst!: (history: HistoryEntry[]) => void;
    const first = new Promise<HistoryEntry[]>((resolve) => { finishFirst = resolve; });
    apiMock.getVideoWatchHistory.mockReturnValueOnce(first)
      .mockResolvedValueOnce([{ episodeName: '第2集', progressSeconds: 31 }]);
    const { container } = render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    const manifestParsed = (index: number) => {
      hlsMock.instances[index].handlers.get('manifest_parsed')?.forEach((handler) => handler());
    };
    act(() => manifestParsed(0));
    fireEvent.keyDown(window, { key: 'n', code: 'KeyN' });
    await act(async () => manifestParsed(1));
    expect(getVideo(container).currentTime).toBe(31);
    await act(async () => finishFirst([{ episodeName: '第1集', progressSeconds: 93 }]));
    expect(getVideo(container).currentTime).toBe(31);
  });

  it('persists progress on pagehide using a keepalive beacon', async () => {
    render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()} />);
    await waitFor(() => expect(hlsMock.instances.length).toBe(1));

    const video = getVideo(document.body);
    Object.defineProperty(video, 'currentTime', { configurable: true, value: 42 });

    window.dispatchEvent(new Event('pagehide'));

    expect(memoryStorage.getItem(watchProgressKey('alice', detail.vodName, '第1集'))).toBe('42');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/history',
      expect.objectContaining({ method: 'POST', keepalive: true })
    );
  });

  it('keeps the retry controls when a fallback switch is cancelled or fails', async () => {
    const sources = ['测试源', '备用源'].map((sourceName, i) => ({
      sourceName, sourceId: 's' + (i + 1), vodId: 'v1', vodRemarks: '', vodTime: '',
    }));
    const switchSource = vi.fn().mockResolvedValue(false);
    const view = render(<VideoPlayerModal userId="alice" detail={detail} onClose={vi.fn()}
      allSources={sources} onSwitchSource={switchSource} />);
    await waitFor(() => expect(hlsMock.instances.length).toBe(1));
    act(() => {
      hlsMock.instances[0].handlers.get('error')?.forEach(fn => fn(null, { fatal: true, details: 'offline' }));
    });
    await act(async () => { fireEvent.click(view.getByText('一键换源 [备用源]')); });
    expect(switchSource).toHaveBeenCalledWith(sources[1]);
    expect(view.getByText('重试本源')).toBeTruthy();
    expect(view.getByText('播放源加载失败 (offline)')).toBeTruthy();
  });
});
