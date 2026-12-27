package storage

import (
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/model"

	_ "modernc.org/sqlite"
)

type DB struct {
	db             *sql.DB
	dbPath         string
	mu             sync.RWMutex
	sourceRevision uint64
	cachedSettings *model.Settings
	settingsMu     sync.RWMutex
	closeChan      chan struct{}
}

func InitDB(dbPath string, jsonSourcePath string) (*DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		absPath = dbPath
	}

	dir := filepath.Dir(absPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			slog.Error("failed to create data directory", "error", err)
		}
	}

	// Pre-create file to avoid Windows permissions issues
	if f, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0666); err == nil {
		f.Close()
	} else {
		slog.Warn("pre-open file warning", "error", err)
	}

	// Apply connection-level PRAGMAs through the DSN so *every* pooled connection gets
	// busy_timeout/synchronous/cache_size, not just the first connection used by db.Exec.
	// Without this, concurrent writes/checkpoints can return SQLITE_BUSY immediately and
	// settings reads may silently fall back to defaults.
	pragmaParams := []string{
		"_pragma=busy_timeout(5000)",
		"_pragma=journal_mode(WAL)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=cache_size(-64000)", // 64MB cache
		"_pragma=temp_store(MEMORY)",
	}
	dsn := absPath + "?" + strings.Join(pragmaParams, "&")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite database: %w", err)
	}

	db.SetMaxOpenConns(max(4, runtime.NumCPU()))
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(time.Hour)

	s := &DB{db: db, dbPath: absPath, closeChan: make(chan struct{})}
	if err := s.createTables(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to create tables: %w", err)
	}

	if err := s.initSources(jsonSourcePath); err != nil {
		slog.Warn("init sources failed", "error", err)
	}

	if err := s.initDefaultSettings(); err != nil {
		slog.Warn("init settings failed", "error", err)
	}

	if err := s.initDefaultAdmin(); err != nil {
		slog.Warn("init default admin failed", "error", err)
	}

	// Backfill the stable relative path for legacy tasks now that settings exist.
	// Must run after initDefaultSettings so the JWT secret / download dir are real
	// DB values rather than pre-cached defaults.
	if err := s.backfillTaskRelativePaths(); err != nil {
		slog.Warn("backfill relative_path failed", "error", err)
	}

	// Pre-warm settings in-memory cache
	_ = s.getSettingsNoLock()

	// Periodic WAL checkpoint maintenance
	go s.startWALMaintenance(1 * time.Hour)

	return s, nil
}

func (s *DB) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	select {
	case <-s.closeChan:
		// already closed
		return nil
	default:
		close(s.closeChan)
	}

	// Consolidate WAL log pages into main database and truncate WAL file on graceful exit
	if s.db != nil {
		_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
		return s.db.Close()
	}
	return nil
}

func (s *DB) Ping() error {
	return s.db.Ping()
}

func (s *DB) GetDBPath() string {
	return s.dbPath
}

func (s *DB) createTables() error {
	// 1. Create base tables
	tables := []string{
		`CREATE TABLE IF NOT EXISTS sources (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			api_url TEXT NOT NULL,
			api_type TEXT DEFAULT 'json',
			speed TEXT,
			uptime TEXT,
			total_resources INTEGER DEFAULT 0,
			categories TEXT,
			enabled INTEGER DEFAULT 1,
			latency_ms INTEGER DEFAULT -1,
			last_check_at DATETIME
		);`,
		`CREATE TABLE IF NOT EXISTS download_tasks (
			id TEXT PRIMARY KEY,
			user_id TEXT DEFAULT '',
			username TEXT DEFAULT '',
			title TEXT NOT NULL,
			episode TEXT NOT NULL,
			source_name TEXT NOT NULL,
			source_url TEXT NOT NULL,
			file_path TEXT NOT NULL,
			relative_path TEXT DEFAULT '',
			temp_dir TEXT NOT NULL,
			status TEXT NOT NULL,
			priority INTEGER DEFAULT 0,
			total_segments INTEGER DEFAULT 0,
			downloaded_segments INTEGER DEFAULT 0,
			total_bytes INTEGER DEFAULT 0,
			speed_bytes_sec INTEGER DEFAULT 0,
			progress REAL DEFAULT 0.0,
			error_msg TEXT,
			auto_merge_batch_id TEXT DEFAULT '',
			created_at DATETIME,
			updated_at DATETIME
		);`,
		`CREATE TABLE IF NOT EXISTS staged_deletions (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			original TEXT NOT NULL UNIQUE
		);`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			status INTEGER NOT NULL DEFAULT 1,
			token_version INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME,
			updated_at DATETIME
		);`,
		`CREATE TABLE IF NOT EXISTS watch_history (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			video_title TEXT NOT NULL,
			episode_name TEXT NOT NULL,
			source_name TEXT NOT NULL,
			progress_seconds REAL NOT NULL DEFAULT 0,
			duration_seconds REAL NOT NULL DEFAULT 0,
			poster TEXT NOT NULL DEFAULT '',
			updated_at DATETIME NOT NULL
		);`,
	}

	for _, t := range tables {
		if _, err := s.db.Exec(t); err != nil {
			return fmt.Errorf("failed to create base table: %w", err)
		}
	}

	// 2. Schema migrations for existing databases (ensure newly added columns exist before creating indexes)
	_, _ = s.db.Exec("ALTER TABLE download_tasks ADD COLUMN user_id TEXT DEFAULT '';")
	_, _ = s.db.Exec("ALTER TABLE download_tasks ADD COLUMN username TEXT DEFAULT '';")
	_, _ = s.db.Exec("ALTER TABLE download_tasks ADD COLUMN priority INTEGER DEFAULT 0;")
	_, _ = s.db.Exec("ALTER TABLE download_tasks ADD COLUMN auto_merge_batch_id TEXT DEFAULT '';")
	_, _ = s.db.Exec("ALTER TABLE download_tasks ADD COLUMN relative_path TEXT DEFAULT '';")
	_, _ = s.db.Exec("ALTER TABLE sources ADD COLUMN latency_ms INTEGER DEFAULT -1;")
	_, _ = s.db.Exec("ALTER TABLE sources ADD COLUMN last_check_at DATETIME;")
	_, _ = s.db.Exec("ALTER TABLE users ADD COLUMN token_version INTEGER NOT NULL DEFAULT 0;")

	// 3. Create all indexes safely once table columns are guaranteed to exist
	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_sources_enabled ON sources(enabled);`,
		`CREATE INDEX IF NOT EXISTS idx_sources_latency ON sources(enabled, latency_ms);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_status ON download_tasks(status);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_created ON download_tasks(created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_id ON download_tasks(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_status ON download_tasks(user_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_status_time ON download_tasks(user_id, status, created_at DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_created ON download_tasks(user_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_title ON download_tasks(title);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_priority ON download_tasks(priority DESC, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_pending_sched ON download_tasks(status, priority DESC, created_at ASC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_title_ep ON download_tasks(user_id, title, episode);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_auto_merge ON download_tasks(auto_merge_batch_id);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_relative_path ON download_tasks(relative_path);`,
		`CREATE INDEX IF NOT EXISTS idx_users_created_id ON users(created_at, id);`,
		`CREATE INDEX IF NOT EXISTS idx_users_role ON users(role);`,
		`CREATE INDEX IF NOT EXISTS idx_users_status ON users(status);`,
		// Usernames must be unique case-insensitively: Windows directories are
		// case-insensitive, so "Alice" and "alice" would share the same download folder.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_username_nocase ON users(username COLLATE NOCASE);`,
		`CREATE INDEX IF NOT EXISTS idx_watch_history_user_time ON watch_history(user_id, updated_at DESC);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_watch_history_unique ON watch_history(user_id, video_title, episode_name);`,
		`CREATE INDEX IF NOT EXISTS idx_watch_history_user_title_time ON watch_history(user_id, video_title, updated_at DESC);`,
	}

	for _, idx := range indexes {
		if _, err := s.db.Exec(idx); err != nil {
			slog.Warn("create index failed", "error", err)
		}
	}

	// 4. Data fixes & updates
	_, _ = s.db.Exec("UPDATE download_tasks SET user_id = (SELECT id FROM users WHERE role = 'admin' LIMIT 1), username = (SELECT username FROM users WHERE role = 'admin' LIMIT 1) WHERE (user_id = '' OR user_id IS NULL) AND EXISTS (SELECT 1 FROM users WHERE role = 'admin');")

	// Disambiguate mirror sources with identical names
	_, _ = s.db.Exec("UPDATE sources SET name = '红牛资源站 (备用)' WHERE api_url LIKE '%api.hnzy2.com%' AND name = '红牛资源站';")
	_, _ = s.db.Exec("UPDATE sources SET name = '速播资源站 (线路2)' WHERE api_url LIKE '%suboziyuan.net%' AND name = '速播资源站';")
	_, _ = s.db.Exec("UPDATE sources SET name = '金鹰资源站 (备用)' WHERE api_url LIKE '%api.jyzy.com%' AND name = '金鹰资源站';")

	return nil
}
