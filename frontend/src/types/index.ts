export interface Source {
  id: string;
  name: string;
  api: string;
  apiType: string;
  speed: string;
  uptime: string;
  totalResources: number;
  categories: string[];
  enabled: boolean;
  latencyMs: number;
  lastCheckAt?: string;
}

export interface AggregatedSource {
  sourceId: string;
  sourceName: string;
  vodId: string | number;
  vodRemarks: string;
  vodTime: string;
  latencyMs?: number;
}

export interface AggregatedVideo {
  title: string;
  typeName: string;
  year: string;
  area: string;
  poster: string;
  remarks: string;
  actor: string;
  director: string;
  content: string;
  sources: AggregatedSource[];
}

export interface Episode {
  name: string;
  url: string;
}

export interface Playlist {
  from: string;
  playerName: string;
  episodes: Episode[];
}

export interface VideoDetail {
  sourceId: string;
  sourceName: string;
  vodId: string | number;
  vodName: string;
  typeName: string;
  vodPic: string;
  vodActor: string;
  vodRemarks: string;
  vodYear: string;
  vodArea: string;
  vodContent: string;
  playlists: Playlist[];
}

export type TaskStatus = 'pending' | 'downloading' | 'paused' | 'merging' | 'completed' | 'failed';

export interface DownloadTask {
  id: string;
  userId?: string;
  username?: string;
  title: string;
  episode: string;
  sourceName: string;
  sourceUrl: string;
  filePath: string;
  relativePath?: string;
  tempDir: string;
  status: TaskStatus;
  priority?: number;
  totalSegments: number;
  downloadedSegments: number;
  totalBytes: number;
  speedBytesSec: number;
  progress: number;
  errorMsg: string;
  createdAt: string;
  updatedAt: string;
  autoMergeBatchId?: string;
}

export interface DownloadEvent {
  taskId: string;
  userId?: string;
  title: string;
  episode: string;
  status: TaskStatus;
  progress: number;
  speedFormatted?: string;
  speedBytesSec?: number;
  downloadedSegments?: number;
  totalSegments?: number;
  totalBytes?: number;
  errorMsg?: string;
}

export interface Settings {
  downloadDir: string;
  maxConcurrentTasks: number;
  maxThreadsPerTask: number;
  enableFFmpeg: boolean;
  ffmpegPath: string;
  allowRegistration?: boolean;
  jwtSecret?: string;
  minFreeDiskGB?: number;
  maxDownloadSpeedMB?: number;
}

export interface DiskSpaceInfo {
  totalBytes: number;
  freeBytes: number;
  availableBytes: number;
  usedBytes: number;
  usagePercent: number;
  totalFormat: string;
  availableFormat: string;
}

export interface SystemInfo {
  hasFFmpeg: boolean;
  downloadDir: string;
  diskSpace?: DiskSpaceInfo;
}

export interface TempStats {
  totalBytes: number;
  totalFormat: string;
  totalFolders: number;
  orphanedFolders: number;
  orphanedBytes: number;
  orphanedFormat: string;
}

export interface VacuumResult {
  bytesBefore: number;
  bytesAfter: number;
  freedBytes: number;
  sizeBeforeFormat: string;
  sizeAfterFormat: string;
  freedFormat: string;
}

export type UserRole = 'admin' | 'user';

export interface User {
  id: string;
  username: string;
  role: UserRole;
  status: number; // 1: active, 0: disabled
  createdAt: string;
  updatedAt: string;
}

export interface AuthResponse {
  token: string;
  user: User;
}

export interface AdminUserPage {
  users: User[];
  page: number;
  pageSize: number;
  total: number;
  counts: Record<'all' | UserRole, number>;
}

export interface AdminStats {
  totalUsers: number;
  activeUsers: number;
  totalSources: number;
  enabledSources: number;
  checkedSources: number;
  onlineSources: number;
  averageLatencyMs: number;
  totalTasks: number;
  activeTasks: number;
  completedTasks: number;
  totalStorageBytes: number;
  uptimeSeconds: number;
  goroutines: number;
  memoryAllocMb: number;
}

export interface WatchHistory {
  id: string;
  userId: string;
  videoTitle: string;
  episodeName: string;
  sourceName: string;
  progressSeconds: number;
  durationSeconds: number;
  poster?: string;
  updatedAt: string;
}

export type DiagnosticStatus = 'pass' | 'warn' | 'fail';

export interface DiagnosticItem {
  name: string;
  category: 'database' | 'storage' | 'engine' | 'sources' | 'runtime' | string;
  status: DiagnosticStatus;
  summary: string;
  details: string;
  suggestion?: string;
}

export interface SystemHealthReport {
  overallScore: number;
  overallStatus: 'healthy' | 'warning' | 'critical';
  diagnosedAt: string;
  items: DiagnosticItem[];
  summary: string;
}
