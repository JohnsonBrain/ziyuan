import type { AggregatedVideo } from '../types';
import { deduplicateSources } from './source';

export function mergeSearchResults(byTitle: Map<string, AggregatedVideo>, incoming: AggregatedVideo[]): boolean {
  let changed = false;
  for (const item of incoming) {
    const title = item.title.trim().toLowerCase();
    const previous = byTitle.get(title);
    if (!previous) {
      byTitle.set(title, { ...item, sources: deduplicateSources(item.sources) });
      changed = true;
      continue;
    }
    const sources = deduplicateSources([...item.sources, ...previous.sources]);
    const sameSources = sources.length === previous.sources.length && sources.every((source, index) => {
      const old = previous.sources[index];
      return source.sourceId === old.sourceId && source.vodId === old.vodId &&
        source.vodRemarks === old.vodRemarks && source.vodTime === old.vodTime &&
        source.sourceName === old.sourceName && source.latencyMs === old.latencyMs;
    });
    const poster = previous.poster || item.poster;
    const actor = previous.actor || item.actor;
    const content = previous.content || item.content;
    if (sameSources && poster === previous.poster && actor === previous.actor && content === previous.content) continue;
    byTitle.set(title, { ...previous, sources, poster, actor, content });
    changed = true;
  }
  return changed;
}

// Older servers omit the order. Keep any unmatched titles at the end so an
// incomplete completion event never removes a result already on screen.
export function orderStreamResults(byTitle: Map<string, AggregatedVideo>, titles: string[]): AggregatedVideo[] {
  const remaining = new Map(byTitle);
  const ordered: AggregatedVideo[] = [];
  for (const title of titles) {
    const key = title.trim().toLowerCase();
    const item = remaining.get(key);
    if (item) {
      ordered.push(item);
      remaining.delete(key);
    }
  }
  return ordered.concat(Array.from(remaining.values()));
}

/** Smart semantic category mapping bridging upstream CMS subgenre tags. */
export function matchCategory(typeName: string, category: string): boolean {
  if (!typeName) return false;
  const tn = typeName.trim();
  if (category === '全部') return true;

  if (category === '电影') {
    return (
      tn.includes('电影') ||
      tn.endsWith('片') ||
      tn.includes('微电影') ||
      tn.includes('动作') ||
      tn.includes('喜剧') ||
      tn.includes('科幻') ||
      tn.includes('爱情') ||
      tn.includes('剧情') ||
      tn.includes('战争') ||
      tn.includes('恐怖') ||
      tn.includes('惊悚') ||
      tn.includes('悬疑') ||
      tn.includes('纪录')
    );
  }
  if (category === '电视剧') {
    return (
      tn.includes('电视剧') ||
      tn.includes('剧集') ||
      tn.includes('国产剧') ||
      tn.includes('欧美剧') ||
      tn.includes('韩剧') ||
      tn.includes('日剧') ||
      tn.includes('港剧') ||
      tn.includes('台剧') ||
      tn.includes('泰剧') ||
      tn.includes('海外剧') ||
      (tn.endsWith('剧') && !tn.includes('短剧'))
    );
  }
  if (category === '短剧') {
    return tn.includes('短剧') || tn.includes('微剧') || tn.includes('爽剧');
  }
  if (category === '动漫') {
    return tn.includes('动漫') || tn.includes('动画') || tn.includes('国漫') || tn.includes('日漫') || tn.includes('番剧');
  }
  if (category === '综艺') {
    return tn.includes('综艺') || tn.includes('真人秀') || tn.includes('脱口秀') || tn.includes('晚会') || tn.includes('演艺');
  }
  return tn.includes(category);
}

export type SearchSortType = 'default' | 'sources' | 'year';

export interface SearchResultFilterOptions {
  category: string;
  year: string;
  sourceFilter: string;
  sortBy: SearchSortType;
}

/** Filter search results by category/year/source and sort by the chosen field. */
export function filterAndSortResults(
  results: AggregatedVideo[],
  favorites: AggregatedVideo[],
  opts: SearchResultFilterOptions
): AggregatedVideo[] {
  if (opts.category === '观看历史') return [];
  const baseList = opts.category === '我的追剧' ? favorites : results;

  let list = baseList.filter((item) => {
    if (
      opts.category !== '全部' &&
      opts.category !== '我的追剧' &&
      opts.category !== '观看历史' &&
      !matchCategory(item.typeName, opts.category)
    ) {
      return false;
    }
    if (opts.year !== '全部年份') {
      const yStr = String(item.year || '').trim();
      if (!yStr) return false;
      if (opts.year === '2020及更早') {
        const y = parseInt(yStr, 10);
        if (isNaN(y) || y > 2020) return false;
      } else if (!yStr.includes(opts.year)) {
        return false;
      }
    }
    if (opts.category !== '我的追剧' && opts.sourceFilter !== '全部来源') {
      const hasSource = (item.sources || []).some((s) => s.sourceName === opts.sourceFilter);
      if (!hasSource) return false;
    }
    return true;
  });

  if (opts.sortBy === 'sources') {
    list = [...list].sort((a, b) => b.sources.length - a.sources.length);
  } else if (opts.sortBy === 'year') {
    list = [...list].sort((a, b) => (b.year || '').localeCompare(a.year || ''));
  }

  return list;
}
