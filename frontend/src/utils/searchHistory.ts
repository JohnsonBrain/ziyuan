export const MAX_SEARCH_HISTORY = 20;

/** Prepend a term to history (trimmed), moving it to the front, capped at `max`. */
export function addHistoryTerm(history: string[], term: string, max = MAX_SEARCH_HISTORY): string[] {
  const clean = term.trim();
  if (!clean) return history;
  return [clean, ...history.filter((h) => h !== clean)].slice(0, max);
}

/** Remove a term from history. */
export function removeHistoryTerm(history: string[], term: string): string[] {
  return history.filter((h) => h !== term);
}
