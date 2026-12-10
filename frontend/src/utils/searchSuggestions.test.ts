import { describe, it, expect } from 'vitest';
import {
  HOT_KEYWORDS,
  matchHistorySuggestions,
  matchHotKeywordSuggestions,
  buildSuggestions,
} from './searchSuggestions';

describe('matchHistorySuggestions', () => {
  it('returns the first 8 history entries when the query is empty', () => {
    const history = Array.from({ length: 12 }, (_, i) => `h${i}`);
    expect(matchHistorySuggestions(history, '   ')).toEqual(history.slice(0, 8));
  });

  it('returns case-insensitive matches capped at 6', () => {
    const history = ['Alpha', 'alpine', 'beta', 'ALPS', 'x', 'al', 'alz', 'alq'];
    const out = matchHistorySuggestions(history, 'AL');
    expect(out.length).toBeLessThanOrEqual(6);
    expect(out.every((h) => h.toLowerCase().includes('al'))).toBe(true);
  });
});

describe('matchHotKeywordSuggestions', () => {
  it('returns [] for empty query', () => {
    expect(matchHotKeywordSuggestions(HOT_KEYWORDS, [], '')).toEqual([]);
  });

  it('excludes keywords already present in history', () => {
    const history = ['三体'];
    const out = matchHotKeywordSuggestions(HOT_KEYWORDS, history, '三');
    expect(out).not.toContain('三体');
  });

  it('caps results at 4', () => {
    const many = ['a1', 'a2', 'a3', 'a4', 'a5', 'a6'];
    expect(matchHotKeywordSuggestions(many, [], 'a').length).toBe(4);
  });
});

describe('buildSuggestions', () => {
  it('concatenates history then hot-keyword matches', () => {
    const out = buildSuggestions(['我的三体'], '三体', ['三体']);
    expect(out[0]).toBe('我的三体');
  });
});
