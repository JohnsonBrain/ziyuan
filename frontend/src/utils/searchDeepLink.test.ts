import { describe, it, expect } from 'vitest';
import { parseSearchDeepLink, buildSearchUrl, DEFAULT_CATEGORY, DEFAULT_YEAR } from './searchDeepLink';

describe('parseSearchDeepLink', () => {
  it('reads wd/cat/year from the query', () => {
    expect(parseSearchDeepLink('?wd=abc&cat=电影&year=2023')).toEqual({
      keyword: 'abc',
      category: '电影',
      year: '2023',
    });
  });

  it('applies defaults and trims the keyword', () => {
    expect(parseSearchDeepLink('?wd=  abc  ')).toEqual({
      keyword: 'abc',
      category: DEFAULT_CATEGORY,
      year: DEFAULT_YEAR,
    });
  });

  it('returns defaults for an empty query', () => {
    expect(parseSearchDeepLink('')).toEqual({
      keyword: '',
      category: DEFAULT_CATEGORY,
      year: DEFAULT_YEAR,
    });
  });
});

describe('buildSearchUrl', () => {
  it('drops default category/year when keyword is empty', () => {
    expect(buildSearchUrl('/', '', { keyword: '', category: DEFAULT_CATEGORY, year: DEFAULT_YEAR })).toBe('/');
  });

  it('sets wd for a keyword', () => {
    const url = buildSearchUrl('/', '', { keyword: ' 三体 ', category: DEFAULT_CATEGORY, year: DEFAULT_YEAR });
    expect(url).toBe('/?wd=%E4%B8%89%E4%BD%93');
  });

  it('sets non-default category and year', () => {
    const url = buildSearchUrl('/x', '', { keyword: 'a', category: '电视剧', year: '2024' });
    const params = new URLSearchParams(url.split('?')[1]);
    expect(params.get('wd')).toBe('a');
    expect(params.get('cat')).toBe('电视剧');
    expect(params.get('year')).toBe('2024');
  });

  it('preserves unrelated existing params', () => {
    const url = buildSearchUrl('/p', '?foo=1', { keyword: 'a', category: DEFAULT_CATEGORY, year: DEFAULT_YEAR });
    const params = new URLSearchParams(url.split('?')[1]);
    expect(params.get('foo')).toBe('1');
    expect(params.get('wd')).toBe('a');
  });
});
