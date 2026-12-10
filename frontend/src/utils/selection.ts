/** Return a copy of the set with `id` toggled. */
export function toggleId(prev: Set<string>, id: string): Set<string> {
  const next = new Set(prev);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  return next;
}

/** Toggle a group: remove all when every id is present, otherwise add all. */
export function toggleMany(prev: Set<string>, ids: string[]): Set<string> {
  const next = new Set(prev);
  const allSelected = ids.length > 0 && ids.every((id) => next.has(id));
  if (allSelected) ids.forEach((id) => next.delete(id));
  else ids.forEach((id) => next.add(id));
  return next;
}

/** Return a copy of the set with the ids added. */
export function addMany(prev: Set<string>, ids: string[]): Set<string> {
  const next = new Set(prev);
  ids.forEach((id) => next.add(id));
  return next;
}

/** Return a copy of the set with the ids removed. */
export function removeMany(prev: Set<string>, ids: string[]): Set<string> {
  const next = new Set(prev);
  ids.forEach((id) => next.delete(id));
  return next;
}
