import { describe, it, expect } from 'vitest';
import { parseChineseNumber, parseEpisodeNum, compareEpisodeNames } from './episode';

describe('parseChineseNumber', () => {
  it('parses single digits', () => {
    expect(parseChineseNumber('一')).toBe(1);
    expect(parseChineseNumber('九')).toBe(9);
    expect(parseChineseNumber('两')).toBe(2);
    expect(parseChineseNumber('零')).toBe(0);
  });

  it('parses teens and tens', () => {
    expect(parseChineseNumber('十')).toBe(10);
    expect(parseChineseNumber('十一')).toBe(11);
    expect(parseChineseNumber('二十')).toBe(20);
    expect(parseChineseNumber('二十三')).toBe(23);
  });

  it('parses hundreds and thousands', () => {
    expect(parseChineseNumber('一百')).toBe(100);
    expect(parseChineseNumber('一百零五')).toBe(105);
    expect(parseChineseNumber('一千二百三十四')).toBe(1234);
  });

  it('rejects empty and non-numeric input', () => {
    expect(parseChineseNumber('')).toBe(-1);
    expect(parseChineseNumber('abc')).toBe(-1);
  });
});

describe('parseEpisodeNum', () => {
  it('parses western prefixed/suffixed markers', () => {
    expect(parseEpisodeNum('第01集')).toBe(1);
    expect(parseEpisodeNum('第 12 期')).toBe(12);
    expect(parseEpisodeNum('EP02')).toBe(2);
    expect(parseEpisodeNum('E3')).toBe(3);
    expect(parseEpisodeNum('07话')).toBe(7);
  });

  it('parses Chinese numerals', () => {
    expect(parseEpisodeNum('第一集')).toBe(1);
    expect(parseEpisodeNum('第二十三期')).toBe(23);
    expect(parseEpisodeNum('十回')).toBe(10);
  });

  it('ignores resolution tokens in the fallback', () => {
    expect(parseEpisodeNum('360')).toBe(360);
    expect(parseEpisodeNum('2024 360集')).toBe(360);
    expect(compareEpisodeNames('360', '361')).toBeLessThan(0);
    expect(parseEpisodeNum('1080P')).toBeNull();
    expect(parseEpisodeNum('2160p')).toBeNull();
    expect(parseEpisodeNum('720p 05')).toBe(5);
  });

  it('returns null when no number is present', () => {
    expect(parseEpisodeNum('')).toBeNull();
    expect(parseEpisodeNum('预告片')).toBeNull();
  });
});

describe('compareEpisodeNames', () => {
  it('orders Arabic-numbered episodes numerically', () => {
    const sorted = ['第10集', '第2集', '第1集'].sort(compareEpisodeNames);
    expect(sorted).toEqual(['第1集', '第2集', '第10集']);
  });

  it('orders Chinese-numbered episodes numerically', () => {
    const sorted = ['第三集', '第一集', '第十集'].sort(compareEpisodeNames);
    expect(sorted).toEqual(['第一集', '第三集', '第十集']);
  });

  it('keeps parseable names ahead of unparseable ones', () => {
    expect(compareEpisodeNames('第1集', '花絮')).toBeLessThan(0);
    expect(compareEpisodeNames('花絮', '第1集')).toBeGreaterThan(0);
  });
});
