// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { AggregatedVideo, VideoDetail } from '../types';
import { SearchPage } from './SearchPage';
import { watchProgressKey } from '../utils/watchProgress';
import { createMemoryStorage } from '../test/memoryStorage';

vi.mock('../services/api', () => ({
  api: {
    searchVideos: vi.fn(), searchVideosStream: vi.fn(), getVideoDetail: vi.fn(),
    getWatchHistory: vi.fn(), deleteWatchHistory: vi.fn(), clearWatchHistory: vi.fn(),
  },
}));
vi.mock('../components/VideoPlayerModal', () => ({
  default: ({ detail }: { detail: VideoDetail }) => <div data-testid="player">{detail.vodName}</div>,
}));
const auth = vi.hoisted(() => ({ user: null as { id: string } | null }));
vi.mock('../context/AuthContext', () => ({ useAuth: () => auth }));
vi.mock('../components/Toast', () => {
  const toast = { success: vi.fn(), error: vi.fn(), info: vi.fn() };
  return { useToast: () => toast };
});

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
  window.history.replaceState(null, '', '/');
  window.sessionStorage?.clear();
  window.localStorage?.clear();
  vi.unstubAllGlobals();
  auth.user = null;
});

function signIn(id: string) {
  auth.user = { id };
  localStorage.setItem('zy_auth_user', JSON.stringify(auth.user));
  localStorage.setItem('zy_auth_token', id + '-token');
}

async function openHistory() {
  vi.stubGlobal('localStorage', createMemoryStorage());
  signIn('alice');
  vi.mocked(api.getWatchHistory).mockResolvedValue(['Show', 'show'].map(videoTitle => ({
    id: videoTitle, userId: 'alice', videoTitle, episodeName: '第1集', sourceName: '测试源',
    progressSeconds: 37, durationSeconds: 80, updatedAt: new Date().toISOString(),
  })));
  const view = render(<SearchPage onGoToDownloads={vi.fn()} />);
  fireEvent.click(await screen.findByText('观看历史 (2)'));
  await screen.findByTitle('Show');
  return view;
}

it('removes only the selected title after successful deletion and scopes clearing to its owner', async () => {
  await openHistory();
  const keys = [watchProgressKey('alice', 'Show', '1'), watchProgressKey('alice', 'Show', '2'),
    watchProgressKey('alice', 'show', '1'), watchProgressKey('bob', 'Show', '1')];
  keys.forEach(key => localStorage.setItem(key, '37'));
  const positions = () => keys.map(key => localStorage.getItem(key));
  const remove = () => fireEvent.click(screen.getAllByTitle('删除此条记录')[0]);
  vi.mocked(api.deleteWatchHistory).mockRejectedValueOnce(new Error('offline'));
  await act(async () => { remove(); });
  expect(positions()).toEqual(['37', '37', '37', '37']);
  await act(async () => { remove(); });
  expect(screen.queryByTitle('Show')).toBeNull();
  expect(screen.getByTitle('show')).toBeTruthy();
  expect(positions()).toEqual([null, null, '37', '37']);
  fireEvent.click(screen.getByText('清空所有历史'));
  await act(async () => { fireEvent.click(screen.getByText('清空记录')); });
  expect(api.clearWatchHistory).toHaveBeenCalledTimes(1);
  expect(positions()).toEqual([null, null, null, '37']);
});

it('drops an open clear confirmation when the account changes', async () => {
  const view = await openHistory();
  fireEvent.click(screen.getByText('清空所有历史'));
  expect(screen.getByText('清空记录')).toBeTruthy();
  signIn('bob');
  vi.mocked(api.getWatchHistory).mockResolvedValue([]);
  await act(async () => { view.rerender(<SearchPage onGoToDownloads={vi.fn()} />); });
  expect(screen.queryByText('清空记录')).toBeNull();
  fireEvent.keyDown(window, { key: 'Enter' });
  expect(api.clearWatchHistory).not.toHaveBeenCalled();
});

it('does not play the first unrelated search result for a history item', async () => {
  await openHistory();
  vi.mocked(api.searchVideos).mockResolvedValue({ total: 1, results: [video('Unrelated title')] });
  await act(async () => { fireEvent.click(screen.getByTitle('Show')); });
  expect(api.searchVideos).toHaveBeenCalledWith('Show', 1, [], expect.any(AbortSignal));
  expect(api.getVideoDetail).not.toHaveBeenCalled();
  expect(screen.queryByTestId('player')).toBeNull();
});

function video(title: string, remarks = ''): AggregatedVideo {
  return {
    title, typeName: '电视剧', year: '', area: '', poster: '', remarks: '', actor: '', director: '', content: '',
    sources: [{ sourceId: 'source', sourceName: '测试源', vodId: remarks ? 2 : 1, vodRemarks: remarks, vodTime: '' }],
  };
}

async function submit(keyword: string) {
  const input = screen.getByRole('textbox');
  fireEvent.change(input, { target: { value: keyword } });
  await act(async () => { fireEvent.submit(input.closest('form')!); });
}

it('renders batches immediately, then saves only the final ranking and keeps input edits separate', async () => {
  const storage = createMemoryStorage();
  vi.stubGlobal('sessionStorage', storage);
  const writes = vi.spyOn(storage, 'setItem');
  const snapshots = () => writes.mock.calls.filter(([key]) => key === 'zy_search_cache');
  let stream!: Parameters<typeof api.searchVideosStream>[1];
  let finish!: () => void;
  vi.mocked(api.searchVideosStream).mockImplementation((_keyword, options) => new Promise(resolve => {
    stream = options;
    finish = resolve;
  }));
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  writes.mockClear();
  await submit('三体');
  act(() => stream.onBatch({ source: 'A', finishedSources: 1, totalSources: 2, items: [video('三体前传')] }));
  expect(screen.getByTitle('三体前传')).toBeTruthy();
  act(() => stream.onBatch({ source: 'B', finishedSources: 2, totalSources: 2, items: [video('三体')] }));
  expect(snapshots()).toHaveLength(0);
  await act(async () => {
    stream.onDone?.({ total: 2, keyword: '三体', orderedTitles: ['三体', '三体前传'] });
    finish();
  });
  expect(screen.getAllByTitle(/^三体(前传)?$/).map(el => el.title)).toEqual(['三体', '三体前传']);
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '下一部' } });
  expect(snapshots()).toHaveLength(1);
  expect(JSON.parse(snapshots()[0][1])).toMatchObject({ submittedKeyword: '三体', results: [{ title: '三体' }, { title: '三体前传' }] });
  expect(storage.getItem('zy_search_draft')).toBe('下一部');
});

it('restores a draft before the first search without creating a result snapshot', () => {
  const storage = createMemoryStorage();
  vi.stubGlobal('sessionStorage', storage);
  storage.setItem('zy_search_draft', '尚未提交');
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  expect(screen.getByDisplayValue('尚未提交')).toBeTruthy();
  expect(storage.getItem('zy_search_cache')).toBeNull();
  expect(api.searchVideosStream).not.toHaveBeenCalled();
});

it('restores legacy results and saves view changes without rewriting them', () => {
  vi.stubGlobal('scrollTo', vi.fn());
  const storage = createMemoryStorage();
  vi.stubGlobal('sessionStorage', storage);
  storage.setItem('zy_search_cache', JSON.stringify({
    keyword: '剧集', hasSearched: true, selectedCategory: '全部', selectedYear: '全部年份',
    sortBy: 'year', currentPage: 1, pageSize: 10,
    results: Array.from({ length: 16 }, (_, index) => video(`剧集${index + 1}`)),
  }));
  const view = render(<SearchPage onGoToDownloads={vi.fn()} />);
  const sort = () => screen.getByText('智能默认排序').closest('select')!;
  expect(sort().value).toBe('year');
  expect(screen.queryByTitle('剧集11')).toBeNull();
  const writes = vi.spyOn(storage, 'setItem');
  fireEvent.change(sort(), { target: { value: 'sources' } });
  fireEvent.change(screen.getByText('15 条').closest('select')!, { target: { value: '15' } });
  fireEvent.click(screen.getByText('电视剧', { selector: 'button' }));
  fireEvent.click(screen.getByText('2', { selector: 'button' }));
  expect(screen.getByTitle('剧集16')).toBeTruthy();
  expect(writes.mock.calls.some(([key]) => key === 'zy_search_cache')).toBe(false);

  view.unmount();
  window.history.replaceState(null, '', '/');
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  expect(sort().value).toBe('sources');
  expect(screen.getByText('15 条').closest('select')!.value).toBe('15');
  expect(screen.getByTitle('剧集16')).toBeTruthy();
  expect(screen.queryByTitle('剧集1')).toBeNull();
  expect(new URLSearchParams(window.location.search).get('cat')).toBe('电视剧');
});

it('keeps a source that returns late and clears it when the next search has no such source', async () => {
  vi.mocked(api.searchVideosStream).mockImplementation(async (keyword, options) => {
    const other = video(keyword + '番外');
    other.sources[0].sourceName = '另一源';
    const total = keyword === '第三部' ? 1 : 2;
    options.onBatch({ source: '另一源', finishedSources: 1, totalSources: total, items: [other] });
    if (total === 2) {
      await new Promise(resolve => setTimeout(resolve, 0));
      options.onBatch({ source: '测试源', finishedSources: 2, totalSources: total, items: [video(keyword)] });
    }
    options.onDone?.({ total, keyword });
  });
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  await submit('第一部');
  await screen.findByTitle('第一部');
  fireEvent.change(screen.getByText('全部采集站点').closest('select')!, { target: { value: '测试源' } });
  await submit('第二部');
  await screen.findByTitle('第二部');
  expect(screen.queryByTitle('第二部番外')).toBeNull();
  await submit('第三部');
  expect(await screen.findByTitle('第三部番外')).toBeTruthy();
});

it('keeps pagination with the submitted search and ignores an older page after a new search', async () => {
  vi.mocked(api.searchVideosStream).mockImplementation(async (keyword, options) => {
    options.onBatch({ source: '测试源', finishedSources: 1, totalSources: 1, items: [video(keyword)] });
    options.onDone?.({ total: 1, keyword });
  });
  let finishPage!: (result: { total: number; results: AggregatedVideo[] }) => void;
  vi.mocked(api.searchVideos).mockReturnValueOnce(new Promise(resolve => { finishPage = resolve; }));
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  await submit('第一部');
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '第二部' } });
  expect(new URLSearchParams(window.location.search).get('wd')).toBe('第一部');
  fireEvent.click(screen.getByText(/抓取采集站第 2 页/));
  const [query, page, , signal] = vi.mocked(api.searchVideos).mock.calls[0];
  expect([query, page]).toEqual(['第一部', 2]);
  await submit('第二部');
  expect(signal?.aborted).toBe(true);
  await act(async () => finishPage({ total: 1, results: [video('迟到的第一页续集')] }));
  expect(screen.queryByTitle('迟到的第一页续集')).toBeNull();
  expect(screen.getByTitle('第二部')).toBeTruthy();
  expect(screen.getByText(/抓取采集站第 2 页/)).toBeTruthy();
});

it('counts unchanged and empty pages together and restarts the count on a source upgrade', async () => {
  const storage = createMemoryStorage();
  vi.stubGlobal('sessionStorage', storage);
  const writes = vi.spyOn(storage, 'setItem');
  vi.mocked(api.searchVideosStream).mockImplementation(async (keyword, options) => {
    options.onBatch({ source: '测试源', finishedSources: 1, totalSources: 1, items: [video(keyword)] });
    options.onDone?.({ total: 1, keyword });
  });
  const upgraded = video('测试剧', '高清');
  for (const results of [[video('测试剧')], [], [upgraded], [upgraded], [], [upgraded]]) {
    vi.mocked(api.searchVideos).mockResolvedValueOnce({ total: results.length, results });
  }
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  await submit('测试剧');
  writes.mockClear();
  for (let page = 2; page <= 7; page++) {
    await act(async () => { fireEvent.click(screen.getByText(new RegExp(`抓取采集站第 ${page} 页`))); });
  }
  expect(screen.getByTitle(/测试源.*高清/)).toBeTruthy();
  expect(screen.getByText(/连续 3 页/)).toBeTruthy();
  expect(writes.mock.calls.filter(([key]) => key === 'zy_search_cache')).toHaveLength(1);
  await submit('下一部');
  expect(screen.getByText(/抓取采集站第 2 页/)).toBeTruthy();
});

it('discards pending stream results when navigating back to an empty search', async () => {
  let finish!: () => void;
  vi.mocked(api.searchVideosStream).mockImplementation((keyword, options) => new Promise(resolve => {
    finish = () => {
      options.onBatch({ source: '测试源', finishedSources: 1, totalSources: 1, items: [video(keyword)] });
      options.onDone?.({ total: 1, keyword });
      resolve();
    };
  }));
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  await submit('已取消');
  window.history.replaceState(null, '', '/');
  fireEvent(window, new PopStateEvent('popstate'));
  await act(async () => finish());
  expect(screen.queryByTitle('已取消')).toBeNull();
  expect(screen.queryByText(/抓取采集站第 2 页/)).toBeNull();
});

it('uses an upgraded stream source even when the source count is unchanged', async () => {
  vi.mocked(api.searchVideosStream).mockImplementation(async (keyword, options) => {
    for (const remarks of ['', '高清']) {
      options.onBatch({ source: '测试源', finishedSources: 1, totalSources: 1, items: [video(keyword, remarks)] });
    }
    options.onDone?.({ total: 1, keyword });
  });
  render(<SearchPage onGoToDownloads={vi.fn()} />);
  await submit('测试剧');
  expect(screen.getByTitle(/测试源.*高清/)).toBeTruthy();
  const refreshed = video('测试剧', '高清');
  refreshed.sources[0].latencyMs = 36;
  vi.mocked(api.searchVideos).mockResolvedValueOnce({ total: 1, results: [refreshed] });
  fireEvent.click(screen.getByText(/抓取采集站第 2 页/));
  expect(await screen.findByTitle(/测试源.*高清.*36ms/)).toBeTruthy();
});

const playable = {
  vodName: 'Show', playlists: [{ episodes: [{ name: '01', url: 'movie' }] }],
} as VideoDetail;

it('cancels a pending history lookup and ignores a late reply', async () => {
  await openHistory();
  let finish!: (value: { total: number; results: AggregatedVideo[] }) => void;
  vi.mocked(api.searchVideos).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  fireEvent.click(screen.getByTitle('Show'));
  const signal = vi.mocked(api.searchVideos).mock.calls[0][3];
  fireEvent.click(screen.getByText('取消加载'));
  expect(signal?.aborted).toBe(true);
  await act(async () => finish({ total: 1, results: [video('Show')] }));
  expect(api.getVideoDetail).not.toHaveBeenCalled();
  expect(screen.queryByText('取消加载')).toBeNull();
});

it('aborts history playback when accounts change during the detail request', async () => {
  const view = await openHistory();
  vi.mocked(api.searchVideos).mockResolvedValueOnce({ total: 1, results: [video('Show')] });
  let finish!: (value: VideoDetail) => void;
  vi.mocked(api.getVideoDetail).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  await act(async () => { fireEvent.click(screen.getByTitle('Show')); });
  const signal = vi.mocked(api.getVideoDetail).mock.calls[0][2];
  signIn('bob');
  await act(async () => { view.rerender(<SearchPage onGoToDownloads={vi.fn()} />); });
  expect(signal?.aborted).toBe(true);
  await act(async () => finish(playable));
  expect(screen.queryByTestId('player')).toBeNull();
  expect(screen.queryByText('取消加载')).toBeNull();
});

it('does not try fallback sources or replace the newer player after cancellation', async () => {
  await openHistory();
  const first = video('Show');
  first.sources.push({ ...first.sources[0], sourceId: 'backup', sourceName: '备用源' });
  vi.mocked(api.searchVideos).mockResolvedValueOnce({ total: 1, results: [first] })
    .mockResolvedValueOnce({ total: 1, results: [video('show')] });
  let fail!: (err: Error) => void;
  vi.mocked(api.getVideoDetail).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }))
    .mockResolvedValueOnce({ ...playable, vodName: 'new' });
  await act(async () => { fireEvent.click(screen.getByTitle('Show')); });
  await act(async () => { fireEvent.click(screen.getByTitle('show')); });
  expect((await screen.findByTestId('player')).textContent).toBe('new');
  await act(async () => fail(new Error('late failure')));
  expect(api.getVideoDetail).toHaveBeenCalledTimes(2);
  expect(screen.getByTestId('player').textContent).toBe('new');
});
