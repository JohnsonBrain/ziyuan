/** Format a duration in seconds as `m:ss` (minutes are not zero-padded). */
export function formatTime(secs: number): string {
  const safe = Number.isFinite(secs) && secs > 0 ? secs : 0;
  const m = Math.floor(safe / 60);
  const s = Math.floor(safe % 60);
  return `${m}:${s < 10 ? '0' : ''}${s}`;
}

/** Format a bytes-per-second rate into a human readable download speed. */
export function formatSpeed(bytesSec: number): string {
  if (!bytesSec || bytesSec <= 0) return '0 B/s';
  if (bytesSec >= 1024 * 1024) {
    return `${(bytesSec / (1024 * 1024)).toFixed(2)} MB/s`;
  }
  if (bytesSec >= 1024) {
    return `${(bytesSec / 1024).toFixed(1)} KB/s`;
  }
  return `${bytesSec} B/s`;
}

/** Format a byte count as GB/MB (used for task sizes). */
export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 MB';
  if (bytes >= 1024 * 1024 * 1024) {
    return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
