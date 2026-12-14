// @vitest-environment jsdom
import React from 'react';
import { act, cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AuthResponse, User } from '../types';
import { AuthProvider, useAuth } from './AuthContext';

const mocks = vi.hoisted(() => ({
  api: { getCurrentUser: vi.fn(), login: vi.fn(), register: vi.fn() },
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}));
vi.mock('../services/api', () => ({ api: mocks.api }));
vi.mock('../components/Toast', () => ({ useToast: () => mocks.toast }));

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}

const alice: User = { id: 'alice', username: 'alice', role: 'admin', status: 1, createdAt: '', updatedAt: '' };
const bob: User = { ...alice, id: 'bob', username: 'bob', role: 'user' };
const wrapper = ({ children }: { children: React.ReactNode }) => <AuthProvider>{children}</AuthProvider>;

describe('AuthProvider session changes', () => {
  const stored = new Map<string, string>();

  beforeEach(() => {
    vi.clearAllMocks();
    stored.clear();
    stored.set('zy_auth_token', 'alice-token');
    stored.set('zy_auth_user', JSON.stringify(alice));
    vi.stubGlobal('localStorage', {
      getItem: (key: string) => stored.get(key) ?? null,
      setItem: (key: string, value: string) => stored.set(key, value),
      removeItem: (key: string) => stored.delete(key),
    });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it('does not restore a profile after logout while its request is pending', async () => {
    const profile = deferred<User>();
    mocks.api.getCurrentUser.mockReturnValue(profile.promise);
    const { result } = renderHook(useAuth, { wrapper });
    act(() => result.current.logout());
    await act(async () => { profile.resolve(alice); });
    expect(result.current.user).toBeNull();
    expect(stored.has('zy_auth_user')).toBe(false);
  });

  it.each(['success', 'rejection'])('does not overwrite a new login with an old profile %s', async (outcome) => {
    const profile = deferred<User>();
    mocks.api.getCurrentUser.mockReturnValue(profile.promise);
    mocks.api.login.mockResolvedValue({ token: 'bob-token', user: bob });
    const { result } = renderHook(useAuth, { wrapper });
    await act(async () => { await result.current.login('bob', 'password'); });
    await act(async () => {
      if (outcome === 'success') profile.resolve(alice);
      else profile.reject(Object.assign(new Error('disabled'), { status: 403 }));
    });
    expect(result.current.user).toEqual(bob);
    expect(result.current.token).toBe('bob-token');
    expect(stored.get('zy_auth_token')).toBe('bob-token');
  });

  it('does not restore a pending login after logout', async () => {
    mocks.api.getCurrentUser.mockResolvedValue(alice);
    const login = deferred<AuthResponse>();
    mocks.api.login.mockReturnValue(login.promise);
    const { result } = renderHook(useAuth, { wrapper });
    let request!: Promise<void>;
    act(() => { request = result.current.login('bob', 'password'); });
    act(() => result.current.logout());
    await act(async () => { login.resolve({ token: 'bob-token', user: bob }); await request; });
    expect(result.current.user).toBeNull();
    expect(stored.has('zy_auth_token')).toBe(false);
  });

  it('updates the context token after an automatic refresh', async () => {
    mocks.api.getCurrentUser.mockResolvedValue(alice);
    const { result } = renderHook(useAuth, { wrapper });
    await act(async () => {});
    act(() => {
      stored.set('zy_auth_token', 'alice-refreshed');
      window.dispatchEvent(new CustomEvent('zy_auth_changed'));
    });
    expect(result.current.token).toBe('alice-refreshed');
    expect(result.current.user).toEqual(alice);
  });
});
