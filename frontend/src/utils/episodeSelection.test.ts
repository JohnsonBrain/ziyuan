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

import { buildEpisodeChunks } from './episodeSelection';

describe('buildEpisodeChunks', () => {
  it('returns [] when the series fits in a single chunk', () => {
    expect(buildEpisodeChunks(0)).toEqual([]);
    expect(buildEpisodeChunks(10)).toEqual([]);
  });

  it('splits into 10-episode chunks with correct labels', () => {
    const chunks = buildEpisodeChunks(25);
    expect(chunks).toEqual([
      { label: '1-10集', start: 1, end: 10 },
      { label: '11-20集', start: 11, end: 20 },
      { label: '21-25集', start: 21, end: 25 },
    ]);
  });

  it('respects a custom chunk size', () => {
    expect(buildEpisodeChunks(5, 2)).toEqual([
      { label: '1-2集', start: 1, end: 2 },
      { label: '3-4集', start: 3, end: 4 },
      { label: '5-5集', start: 5, end: 5 },
    ]);
  });
});
