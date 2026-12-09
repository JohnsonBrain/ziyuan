import { describe, it, expect } from 'vitest';
import { getErrorMessage } from './error';

describe('getErrorMessage', () => {
  it('returns the message of an Error instance', () => {
    expect(getErrorMessage(new Error('boom'))).toBe('boom');
  });

  it('returns a string thrown value as-is', () => {
    expect(getErrorMessage('plain failure')).toBe('plain failure');
  });

  it('stringifies other primitives', () => {
    expect(getErrorMessage(42)).toBe('42');
    expect(getErrorMessage(null)).toBe('null');
    expect(getErrorMessage(undefined)).toBe('undefined');
  });

  it('stringifies plain objects', () => {
    expect(getErrorMessage({ a: 1 })).toBe('[object Object]');
  });
});
