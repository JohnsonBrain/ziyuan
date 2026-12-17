// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { api } from '../services/api';
import type { AggregatedVideo } from '../types';
import { SearchPage } from './SearchPage';

vi.mock('../services/api', () => ({
  api: { searchVideos: vi.fn(), searchVideosStream: vi.fn() },
}));
vi.mock('../context/AuthContext', () => ({ useAuth: () => ({ user: null }) }));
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
