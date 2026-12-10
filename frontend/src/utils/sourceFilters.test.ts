import { describe, it, expect } from 'vitest';
import type { Source } from '../types';
import { filterAndSortSources, SourceFilterOptions } from './sourceFilters';

function src(overrides: Partial<Source>): Source {
  return {
    id: 'id',
    name: 'Name',
    api: 'https://example.com/api',
    apiType: 'json',
    speed: 'fast',
    uptime: '99',
    totalResources: 0,
    enabled: true,
    latencyMs: -1,
    ...overrides,
  } as Source;
}

const baseOpts: SourceFilterOptions = {
  text: '',
  status: 'all',
  speed: 'all',
  sortField: 'default',
  sortOrder: 'asc',
};

describe('filterAndSortSources', () => {
  const sources = [
    src({ id: 'a', name: 'Alpha', api: 'https://alpha.com', enabled: true, speed: 'fast', latencyMs: 100, totalResources: 50 }),
    src({ id: 'b', name: 'Beta', api: 'https://beta.com', enabled: false, speed: 'slow', latencyMs: 900, totalResources: 10 }),
    src({ id: 'c', name: 'Gamma', api: 'https://gamma.com', enabled: true, speed: 'medium', latencyMs: 0, totalResources: 30 }),
  ];

  it('filters by text (case-insensitive) across name and api', () => {
    expect(filterAndSortSources(sources, { ...baseOpts, text: 'alpha' }).map((s) => s.id)).toEqual(['a']);
    expect(filterAndSortSources(sources, { ...baseOpts, text: 'GAMMA' }).map((s) => s.id)).toEqual(['c']);
  });

  it('filters by enabled status', () => {
    expect(filterAndSortSources(sources, { ...baseOpts, status: 'enabled' }).map((s) => s.id)).toEqual(['a', 'c']);
    expect(filterAndSortSources(sources, { ...baseOpts, status: 'disabled' }).map((s) => s.id)).toEqual(['b']);
  });

  it('filters by speed', () => {
    expect(filterAndSortSources(sources, { ...baseOpts, speed: 'slow' }).map((s) => s.id)).toEqual(['b']);
  });

  it('sorts by latency ascending, pushing untested (<=0) last', () => {
    expect(filterAndSortSources(sources, { ...baseOpts, sortField: 'latency', sortOrder: 'asc' }).map((s) => s.id)).toEqual(['a', 'b', 'c']);
  });

  it('sorts by resources descending', () => {
    expect(filterAndSortSources(sources, { ...baseOpts, sortField: 'resources', sortOrder: 'desc' }).map((s) => s.id)).toEqual(['a', 'c', 'b']);
  });

  it('sorts by name ascending', () => {
    expect(filterAndSortSources(sources, { ...baseOpts, sortField: 'name', sortOrder: 'asc' }).map((s) => s.id)).toEqual(['a', 'b', 'c']);
  });
});
