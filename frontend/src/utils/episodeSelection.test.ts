import { describe, it, expect } from 'vitest';
import { parseEpisodeRangeExpression } from './episodeSelection';

describe('parseEpisodeRangeExpression', () => {
  it('parses simple ranges', () => {
    expect(parseEpisodeRangeExpression('1-3', 5)).toEqual([1, 2, 3]);
  });

  it('parses mixed list and range tokens', () => {
    expect(parseEpisodeRangeExpression('1-3, 6', 10)).toEqual([1, 2, 3, 6]);
  });

  it('supports the ~ range separator', () => {
    expect(parseEpisodeRangeExpression('2~4', 5)).toEqual([2, 3, 4]);
  });

  it('normalizes reversed ranges', () => {
    expect(parseEpisodeRangeExpression('5-3', 10)).toEqual([3, 4, 5]);
  });

  it('clamps to [1, total]', () => {
    expect(parseEpisodeRangeExpression('0-99', 5)).toEqual([1, 2, 3, 4, 5]);
  });

  it('dedupes and sorts', () => {
    expect(parseEpisodeRangeExpression('3 4 3', 10)).toEqual([3, 4]);
  });

  it('ignores invalid tokens', () => {
    expect(parseEpisodeRangeExpression('abc, ,x-y', 10)).toEqual([]);
  });

  it('returns [] for zero total', () => {
    expect(parseEpisodeRangeExpression('1-3', 0)).toEqual([]);
  });
});
