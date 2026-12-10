import { describe, it, expect } from 'vitest';
import { addHistoryTerm, removeHistoryTerm, MAX_SEARCH_HISTORY } from './searchHistory';

describe('addHistoryTerm', () => {
  it('prepends a new term', () => {
    expect(addHistoryTerm(['a', 'b'], 'c')).toEqual(['c', 'a', 'b']);
  });

  it('moves an existing term to the front without duplicating', () => {
    expect(addHistoryTerm(['a', 'b', 'c'], 'b')).toEqual(['b', 'a', 'c']);
  });

  it('trims the term', () => {
    expect(addHistoryTerm(['a'], '  bc  ')).toEqual(['bc', 'a']);
  });

  it('ignores empty/whitespace terms', () => {
    const history = ['a'];
    expect(addHistoryTerm(history, '   ')).toBe(history);
  });

  it('caps at the max length', () => {
    const long = Array.from({ length: MAX_SEARCH_HISTORY }, (_, i) => `t${i}`);
    const out = addHistoryTerm(long, 'new');
    expect(out).toHaveLength(MAX_SEARCH_HISTORY);
    expect(out[0]).toBe('new');
    expect(out).not.toContain(`t${MAX_SEARCH_HISTORY - 1}`);
  });
});

describe('removeHistoryTerm', () => {
  it('removes a matching term', () => {
    expect(removeHistoryTerm(['a', 'b', 'c'], 'b')).toEqual(['a', 'c']);
  });

  it('is a no-op when the term is absent', () => {
    expect(removeHistoryTerm(['a'], 'z')).toEqual(['a']);
  });
});
