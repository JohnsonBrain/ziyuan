import { describe, it, expect } from 'vitest';
import { toggleId, toggleMany, addMany, removeMany } from './selection';

describe('toggleId', () => {
  it('adds then removes an id without mutating the input', () => {
    const start = new Set(['a']);
    const added = toggleId(start, 'b');
    expect([...added]).toEqual(['a', 'b']);
    expect([...start]).toEqual(['a']);
    expect([...toggleId(added, 'a')]).toEqual(['b']);
  });
});

describe('toggleMany', () => {
  it('adds all ids when not all are selected', () => {
    expect([...toggleMany(new Set(['a']), ['a', 'b'])]).toEqual(['a', 'b']);
  });

  it('removes all ids when every id is selected', () => {
    expect([...toggleMany(new Set(['a', 'b', 'c']), ['a', 'b'])]).toEqual(['c']);
  });

  it('does nothing for an empty id list', () => {
    expect([...toggleMany(new Set(['a']), [])]).toEqual(['a']);
  });
});

describe('addMany / removeMany', () => {
  it('adds ids', () => {
    expect([...addMany(new Set(), ['x', 'y'])]).toEqual(['x', 'y']);
  });

  it('removes ids', () => {
    expect([...removeMany(new Set(['x', 'y', 'z']), ['x', 'z'])]).toEqual(['y']);
  });
});
