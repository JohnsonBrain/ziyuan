import { describe, it, expect } from 'vitest';
import { clampPage, pageCount, paginateSlice } from './pagination';

describe('clampPage', () => {
  it('clamps to the valid range', () => {
    expect(clampPage(2, 5)).toBe(2);
    expect(clampPage(0, 5)).toBe(1);
    expect(clampPage(-3, 5)).toBe(1);
    expect(clampPage(9, 5)).toBe(5);
  });
});

describe('pageCount', () => {
  it('computes ceil division, minimum 1', () => {
    expect(pageCount(0, 10)).toBe(1);
    expect(pageCount(10, 10)).toBe(1);
    expect(pageCount(11, 10)).toBe(2);
    expect(pageCount(25, 10)).toBe(3);
  });

  it('is safe for non-positive page size', () => {
    expect(pageCount(10, 0)).toBe(1);
  });
});

describe('paginateSlice', () => {
  const items = Array.from({ length: 25 }, (_, i) => i);
  it('returns the correct slice per page', () => {
    expect(paginateSlice(items, 1, 10)).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);
    expect(paginateSlice(items, 3, 10)).toEqual([20, 21, 22, 23, 24]);
    expect(paginateSlice(items, 9, 10)).toEqual([]);
  });

  it('is safe for non-positive page size', () => {
    expect(paginateSlice(items, 1, 0)).toEqual([]);
  });
});
