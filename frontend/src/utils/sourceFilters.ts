import type { Source } from '../types';

export type StatusFilter = 'all' | 'enabled' | 'disabled';
export type SpeedFilter = 'all' | 'fast' | 'medium' | 'slow';
export type SourceSortField = 'default' | 'latency' | 'resources' | 'name';
export type SourceSortOrder = 'asc' | 'desc';

export interface SourceFilterOptions {
  text: string;
  status: StatusFilter;
  speed: SpeedFilter;
  sortField: SourceSortField;
  sortOrder: SourceSortOrder;
}

/** Filter sources by text/status/speed and sort by the selected field. */
export function filterAndSortSources(sources: Source[], opts: SourceFilterOptions): Source[] {
  const q = opts.text.toLowerCase();
  const list = sources.filter((s) => {
    const matchesText = s.name.toLowerCase().includes(q) || s.api.toLowerCase().includes(q);
    const matchesStatus = opts.status === 'all' ? true : opts.status === 'enabled' ? s.enabled : !s.enabled;
    const matchesSpeed = opts.speed === 'all' || s.speed === opts.speed;
    return matchesText && matchesStatus && matchesSpeed;
  });

  if (opts.sortField === 'default') return list;

  return [...list].sort((a, b) => {
    let comparison = 0;
    switch (opts.sortField) {
      case 'latency': {
        const latA = a.latencyMs > 0 ? a.latencyMs : 999999;
        const latB = b.latencyMs > 0 ? b.latencyMs : 999999;
        comparison = latA - latB;
        break;
      }
      case 'resources':
        comparison = (a.totalResources || 0) - (b.totalResources || 0);
        break;
      case 'name':
        comparison = a.name.localeCompare(b.name, 'zh-CN');
        break;
    }
    return opts.sortOrder === 'asc' ? comparison : -comparison;
  });
}
