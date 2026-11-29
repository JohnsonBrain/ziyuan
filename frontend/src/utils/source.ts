import { AggregatedSource } from '../types';

/**
 * Deduplicate aggregated sources for clean UI presentation and switching.
 * Removes duplicate sources by:
 * 1. sourceId + vodId (exact same record)
 * 2. sourceId + vodRemarks (same source returning redundant records)
 * 3. sourceName + vodRemarks (mirror CMS sources with identical display label)
 * 4. Empty remarks when a richer entry with the same sourceName already exists
 */
export function deduplicateSources(sources?: AggregatedSource[]): AggregatedSource[] {
  if (!sources || sources.length === 0) return [];

  // Find best available remarks for each source name
  const bestRemarksByName = new Map<string, string>();
  for (const s of sources) {
    if (!s) continue;
    const name = (s.sourceName || '').trim();
    const remarks = (s.vodRemarks || '').trim();
    if (name && remarks) {
      const cur = bestRemarksByName.get(name) || '';
      if (remarks.length > cur.length) {
        bestRemarksByName.set(name, remarks);
      }
    }
  }

  const seenIds = new Set<string>();
  const seenSourceRemarks = new Set<string>();
  const seenDisplayKeys = new Set<string>();
  const result: AggregatedSource[] = [];

  for (const s of sources) {
    if (!s) continue;
    const sid = String(s.sourceId || '').trim();
    const vid = String(s.vodId || '').trim();
    const name = (s.sourceName || '').trim();
    const remarks = (s.vodRemarks || '').trim();

    // 1. Exact match by sourceId + vodId
    const idKey = `${sid}___${vid}`;
    if (sid && vid && seenIds.has(idKey)) {
      continue;
    }

    // 2. Exact match by sourceId + remarks
    const sourceRemarkKey = `${sid}___${remarks}`;
    if (sid && seenSourceRemarks.has(sourceRemarkKey)) {
      continue;
    }

    // 3. Exact match by visible display label (sourceName + remarks)
    const displayKey = `${name}___${remarks}`;
    if (name && seenDisplayKeys.has(displayKey)) {
      continue;
    }

    // 4. Skip entry with empty remarks if a richer entry for this sourceName exists
    if (name && !remarks && bestRemarksByName.has(name)) {
      continue;
    }

    if (sid && vid) seenIds.add(idKey);
    if (sid) seenSourceRemarks.add(sourceRemarkKey);
    if (name) seenDisplayKeys.add(displayKey);

    result.push(s);
  }

  return result;
}
