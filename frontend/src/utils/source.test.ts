import { describe, it, expect } from 'vitest';
import type { AggregatedSource } from '../types';
import { deduplicateSources } from './source';

function src(overrides: Partial<AggregatedSource>): AggregatedSource {
  return { sourceId: '', vodId: '', sourceName: '', vodRemarks: '', ...overrides } as AggregatedSource;
}

describe('deduplicateSources', () => {
  it('returns an empty array for null/undefined/empty input', () => {
    expect(deduplicateSources(undefined)).toEqual([]);
    expect(deduplicateSources([])).toEqual([]);
  });

  it('drops duplicate sourceId+vodId records', () => {
    const list = [
      src({ sourceId: 's1', vodId: 'v1', sourceName: 'A', vodRemarks: 'x' }),
      src({ sourceId: 's1', vodId: 'v1', sourceName: 'A', vodRemarks: 'x' }),
    ];
    expect(deduplicateSources(list)).toHaveLength(1);
  });

  it('drops duplicate sourceId+remarks records', () => {
    const list = [
      src({ sourceId: 's1', vodId: 'v1', sourceName: 'A', vodRemarks: 'HD' }),
      src({ sourceId: 's1', vodId: 'v2', sourceName: 'A', vodRemarks: 'HD' }),
    ];
    expect(deduplicateSources(list)).toHaveLength(1);
  });

  it('drops duplicate display label (sourceName+remarks) across mirrors', () => {
    const list = [
      src({ sourceId: 's1', vodId: 'v1', sourceName: 'Same', vodRemarks: '1080P' }),
      src({ sourceId: 's2', vodId: 'v9', sourceName: 'Same', vodRemarks: '1080P' }),
    ];
    expect(deduplicateSources(list)).toHaveLength(1);
  });

  it('skips an empty-remarks entry when a richer one exists for the same source', () => {
    const list = [
      src({ sourceId: 's1', vodId: 'v1', sourceName: 'A', vodRemarks: '1080P' }),
      src({ sourceId: 's1', vodId: 'v2', sourceName: 'A', vodRemarks: '' }),
    ];
    const result = deduplicateSources(list);
    expect(result).toHaveLength(1);
    expect(result[0].vodRemarks).toBe('1080P');
  });

  it('keeps genuinely distinct sources', () => {
    const list = [
      src({ sourceId: 's1', vodId: 'v1', sourceName: 'A', vodRemarks: '4K' }),
      src({ sourceId: 's2', vodId: 'v2', sourceName: 'B', vodRemarks: '1080P' }),
    ];
    expect(deduplicateSources(list)).toHaveLength(2);
  });
});
