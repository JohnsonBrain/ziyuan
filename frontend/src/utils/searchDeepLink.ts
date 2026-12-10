export interface SearchDeepLinkState {
  keyword: string;
  category: string;
  year: string;
}

export const DEFAULT_CATEGORY = '全部';
export const DEFAULT_YEAR = '全部年份';

/** Parse the search page's URL query into state (with defaults applied). */
export function parseSearchDeepLink(search: string): SearchDeepLinkState {
  const params = new URLSearchParams(search);
  return {
    keyword: (params.get('wd') || '').trim(),
    category: params.get('cat') || DEFAULT_CATEGORY,
    year: params.get('year') || DEFAULT_YEAR,
  };
}

/**
 * Build the search page URL from the current path + query, syncing wd/cat/year.
 * Default category/year (and empty keyword) are removed from the query.
 */
export function buildSearchUrl(
  pathname: string,
  currentSearch: string,
  state: SearchDeepLinkState
): string {
  const params = new URLSearchParams(currentSearch);

  const kw = state.keyword.trim();
  if (kw) params.set('wd', kw);
  else params.delete('wd');

  if (state.category && state.category !== DEFAULT_CATEGORY) params.set('cat', state.category);
  else params.delete('cat');

  if (state.year && state.year !== DEFAULT_YEAR) params.set('year', state.year);
  else params.delete('year');

  const qs = params.toString();
  return pathname + (qs ? `?${qs}` : '');
}
