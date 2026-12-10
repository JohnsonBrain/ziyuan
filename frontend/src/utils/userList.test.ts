import { describe, it, expect } from 'vitest';
import type { User } from '../types';
import { countUsersByRole, filterUsers } from './userList';

function user(username: string, role: User['role']): User {
  return { id: username, username, role, status: 1 } as User;
}

const users = [user('alice', 'admin'), user('bob', 'user'), user('carol', 'user')];

describe('countUsersByRole', () => {
  it('counts totals per role', () => {
    expect(countUsersByRole(users)).toEqual({ all: 3, admin: 1, user: 2 });
  });

  it('handles empty list', () => {
    expect(countUsersByRole([])).toEqual({ all: 0, admin: 0, user: 0 });
  });
});

describe('filterUsers', () => {
  it('returns all users when no filter/query', () => {
    expect(filterUsers(users, 'all', '')).toHaveLength(3);
  });

  it('filters by role', () => {
    expect(filterUsers(users, 'admin', '').map((u) => u.username)).toEqual(['alice']);
    expect(filterUsers(users, 'user', '').map((u) => u.username)).toEqual(['bob', 'carol']);
  });

  it('filters by case-insensitive username', () => {
    expect(filterUsers(users, 'all', 'BOB').map((u) => u.username)).toEqual(['bob']);
  });

  it('combines role and search', () => {
    expect(filterUsers(users, 'admin', 'bob')).toHaveLength(0);
    expect(filterUsers(users, 'user', 'bob').map((u) => u.username)).toEqual(['bob']);
  });
});
