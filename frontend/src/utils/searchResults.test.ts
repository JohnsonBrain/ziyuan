import { describe, it, expect } from 'vitest';
import type { AggregatedVideo } from '../types';
import { matchCategory, filterAndSortResults, SearchResultFilterOptions } from './searchResults';

function video(overrides: Partial<AggregatedVideo>): AggregatedVideo {
  return {
    title: 'Show',
    typeName: '',
    year: '',
    sources: [],
    ...overrides,
  } as AggregatedVideo;
}

function src(sourceName: string) {
  return { sourceName } as AggregatedVideo['sources'][number];
}

const baseOpts: SearchResultFilterOptions = {
  category: '全部',
  year: '全部年份',
  sourceFilter: '全部来源',
  sortBy: 'default',
};

describe('matchCategory', () => {
  it('matches "全部" for any non-empty type', () => {
    expect(matchCategory('任意类型', '全部')).toBe(true);
    expect(matchCategory('', '全部')).toBe(false);
  });

  it('classifies movie subgenres', () => {
    expect(matchCategory('科幻片', '电影')).toBe(true);
    expect(matchCategory('动作', '电影')).toBe(true);
    expect(matchCategory('国产剧', '电影')).toBe(false);
  });

  it('classifies TV dramas and excludes short dramas', () => {
    expect(matchCategory('欧美剧', '电视剧')).toBe(true);
    expect(matchCategory('短剧', '电视剧')).toBe(false);
    expect(matchCategory('短剧', '短剧')).toBe(true);
  });
});

describe('filterAndSortResults', () => {
  const results = [
    video({ title: 'A', typeName: '科幻片', year: '2019', sources: [src('S1')] }),
    video({ title: 'B', typeName: '国产剧', year: '2023', sources: [src('S1'), src('S2')] }),
    video({ title: 'C', typeName: '动画', year: '2021', sources: [src('S2')] }),
  ];

  it('returns [] for the watch-history category', () => {
    expect(filterAndSortResults(results, [], { ...baseOpts, category: '观看历史' })).toEqual([]);
  });

  it('filters by category', () => {
    expect(filterAndSortResults(results, [], { ...baseOpts, category: '电影' }).map((v) => v.title)).toEqual(['A']);
  });

  it('filters by "2020及更早" and by specific year', () => {
    expect(filterAndSortResults(results, [], { ...baseOpts, year: '2020及更早' }).map((v) => v.title)).toEqual(['A']);
    expect(filterAndSortResults(results, [], { ...baseOpts, year: '2023' }).map((v) => v.title)).toEqual(['B']);
  });

  it('filters by source name', () => {
    expect(filterAndSortResults(results, [], { ...baseOpts, sourceFilter: 'S2' }).map((v) => v.title)).toEqual(['B', 'C']);
  });

  it('sorts by source count desc and by year desc', () => {
    expect(filterAndSortResults(results, [], { ...baseOpts, sortBy: 'sources' }).map((v) => v.title)).toEqual(['B', 'A', 'C']);
    expect(filterAndSortResults(results, [], { ...baseOpts, sortBy: 'year' }).map((v) => v.title)).toEqual(['B', 'C', 'A']);
  });

  it('uses favorites as the base list for the "我的追剧" category', () => {
    const favorites = [video({ title: 'Fav', sources: [src('S1')] })];
    expect(filterAndSortResults(results, favorites, { ...baseOpts, category: '我的追剧' }).map((v) => v.title)).toEqual(['Fav']);
  });
});
