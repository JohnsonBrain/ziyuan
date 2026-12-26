import type { User } from '../types';

export type UserRoleFilter = 'all' | 'admin' | 'user';

export interface UserCounts {
  all: number;
  admin: number;
  user: number;
}

/** Count users by role. */
export function countUsersByRole(users: User[]): UserCounts {
  return {
    all: users.length,
    admin: users.filter((u) => u.role === 'admin').length,
    user: users.filter((u) => u.role === 'user').length,
  };
}

/** Filter users by role and a case-insensitive username search. */
export function filterUsers(users: User[], roleFilter: UserRoleFilter, searchText: string): User[] {
  const q = searchText.trim().toLowerCase();
  return users.filter((u) => {
    if (roleFilter !== 'all' && u.role !== roleFilter) return false;
    if (q) {
      return u.username.toLowerCase().includes(q);
    }
    return true;
  });
}
