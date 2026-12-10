/**
 * Parse an episode range expression into 1-based episode indices, clamped to [1, total].
 * Supports comma/space separated tokens and `-` or `~` ranges, e.g. "1-5, 8 10~12".
 */
export function parseEpisodeRangeExpression(expr: string, total: number): number[] {
  const indices = new Set<number>();
  if (total <= 0) return [];
  const parts = expr.split(/[,，\s]+/);
  for (const part of parts) {
    const trimmed = part.trim();
    if (!trimmed) continue;
    if (trimmed.includes('-') || trimmed.includes('~')) {
      const [startStr, endStr] = trimmed.split(/[-~]/);
      const s = parseInt(startStr, 10);
      const e = parseInt(endStr, 10);
      if (!isNaN(s) && !isNaN(e)) {
        const from = Math.max(1, Math.min(s, e));
        const to = Math.min(total, Math.max(s, e));
        for (let i = from; i <= to; i++) indices.add(i);
      }
    } else {
      const idx = parseInt(trimmed, 10);
      if (!isNaN(idx) && idx >= 1 && idx <= total) indices.add(idx);
    }
  }
  return Array.from(indices).sort((a, b) => a - b);
}
