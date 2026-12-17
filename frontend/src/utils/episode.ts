/**
 * Utility functions for parsing and comparing Chinese and Western episode numbers.
 */

export const parseChineseNumber = (s: string): number => {
  if (!s) return -1;
  const digits: Record<string, number> = {
    '零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
    '五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
  };
  let total = 0;
  let curr = 0;
  let hasUnit = false;
  for (const ch of s) {
    if (digits[ch] !== undefined) {
      curr = digits[ch];
    } else if (ch === '十') {
      hasUnit = true;
      if (curr === 0) curr = 1;
      total += curr * 10;
      curr = 0;
    } else if (ch === '百') {
      hasUnit = true;
      total += curr * 100;
      curr = 0;
    } else if (ch === '千') {
      hasUnit = true;
      total += curr * 1000;
      curr = 0;
    } else {
      return -1;
    }
  }
  total += curr;
  if (total === 0 && !hasUnit && s !== '零') return -1;
  return total;
};

export const parseEpisodeNum = (ep: string): number | null => {
  if (!ep) return null;
  if (/^\d+$/.test(ep.trim())) return Number(ep);
  // 1. Explicit episode prefix or suffix marker, e.g. "第01集", "第1期", "EP02", "E3", "01集", "02话"
  const mPrefixed = ep.match(/(?:第|ep|e)\s*(\d+)/i) || ep.match(/(\d+)\s*(?:集|话|期|回)/i);
  if (mPrefixed && mPrefixed[1]) {
    return parseInt(mPrefixed[1], 10);
  }
  // 2. Explicit Chinese episode number, e.g. "第一集", "第二期", "十回"
  const mCn = ep.match(/(?:第\s*([零一二两三四五六七八九十百千]+)(?:\s*(?:集|话|期|回))?|([零一二两三四五六七八九十百千]+)\s*(?:集|话|期|回))/i);
  if (mCn) {
    const cnStr = mCn[1] || mCn[2];
    const val = parseChineseNumber(cnStr);
    if (val >= 0) return val;
  }
  // 3. Fallback: filter resolution and match general digits
  const clean = ep.replace(/(?:1080|720|2160|480|360|4k|2k)[pP]?/gi, '');
  const mGeneral = clean.match(/(\d+)/);
  if (mGeneral && mGeneral[1]) {
    return parseInt(mGeneral[1], 10);
  }
  return null;
};

/**
 * Natural comparator for episode names, properly ordering Arabic and Chinese numbered episodes.
 */
export const compareEpisodeNames = (a: string, b: string): number => {
  const numA = parseEpisodeNum(a);
  const numB = parseEpisodeNum(b);
  if (numA !== null && numB !== null && numA !== numB) {
    return numA - numB;
  }
  if (numA !== null && numB === null) return -1;
  if (numA === null && numB !== null) return 1;
  return a.localeCompare(b, undefined, { numeric: true, sensitivity: 'base' });
};
