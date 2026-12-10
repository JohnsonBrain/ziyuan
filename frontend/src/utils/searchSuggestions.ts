export const HOT_KEYWORDS = [
  '三体',
  '繁花',
  '庆余年',
  '周处除三害',
  '流浪地球',
  '狂飙',
  '肖申克的救赎',
  '白夜破晓',
];

/** Suggest from search history: first 8 when no keyword, else matches (max 6). */
export function matchHistorySuggestions(history: string[], keyword: string): string[] {
  const q = keyword.trim().toLowerCase();
  if (!q) return history.slice(0, 8);
  return history.filter((h) => h.toLowerCase().includes(q)).slice(0, 6);
}

/** Suggest hot keywords that match the query but are not already in history (max 4). */
export function matchHotKeywordSuggestions(
  hotKeywords: string[],
  history: string[],
  keyword: string
): string[] {
  const q = keyword.trim().toLowerCase();
  if (!q) return [];
  return hotKeywords.filter((k) => k.toLowerCase().includes(q) && !history.includes(k)).slice(0, 4);
}

/** Combined suggestion list (history first, then hot keywords). */
export function buildSuggestions(
  history: string[],
  keyword: string,
  hotKeywords: string[] = HOT_KEYWORDS
): string[] {
  return [
    ...matchHistorySuggestions(history, keyword),
    ...matchHotKeywordSuggestions(hotKeywords, history, keyword),
  ];
}
