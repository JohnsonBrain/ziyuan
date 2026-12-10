/** Clamp a 1-based page number into the valid range [1, totalPages]. */
export function clampPage(page: number, totalPages: number): number {
  return Math.max(1, Math.min(page, Math.max(1, totalPages)));
}

/** Number of pages for a given item count and page size (always >= 1). */
export function pageCount(itemCount: number, pageSize: number): number {
  if (pageSize <= 0) return 1;
  return Math.max(1, Math.ceil(itemCount / pageSize));
}

/** Return the slice of items belonging to the given 1-based page. */
export function paginateSlice<T>(items: T[], page: number, pageSize: number): T[] {
  if (pageSize <= 0) return [];
  const start = (Math.max(1, page) - 1) * pageSize;
  return items.slice(start, start + pageSize);
}
