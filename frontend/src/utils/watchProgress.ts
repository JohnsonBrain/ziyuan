// JSON quoting keeps separators in titles and episode names unambiguous.
function progressPrefix(userId?: string, title?: string) {
  const owner = 'zy_resume:' + JSON.stringify(userId ?? null) + ':';
  return title === undefined ? owner : owner + JSON.stringify(title.trim()) + ':';
}

export function watchProgressKey(userId: string | undefined, title: string, episode: string) {
  return progressPrefix(userId, title) + JSON.stringify(episode.trim());
}

export function legacyGuestProgressKeys(vodId: string | number, title: string, episode: string) {
  return [
    'zy_prog_title_' + title.trim() + '_' + episode,
    'zy_prog_' + vodId + '_' + episode,
  ];
}

export function clearWatchProgress(userId: string, title?: string) {
  const prefix = progressPrefix(userId, title);
  try {
    const keys: string[] = [];
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (key?.startsWith(prefix)) keys.push(key);
    }
    for (const key of keys) localStorage.removeItem(key);
  } catch {
    // Local storage may be disabled even after the cloud request succeeded.
  }
}

// An old player's cleanup can run after another tab has changed the active account.
export function isCurrentViewer(userId?: string): userId is string {
  try {
    return !!userId && !!localStorage.getItem('zy_auth_token') &&
      JSON.parse(localStorage.getItem('zy_auth_user') || 'null')?.id === userId;
  } catch {
    return false;
  }
}
