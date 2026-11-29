package storage

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

type DB struct {
	db             *sql.DB
	dbPath         string
	mu             sync.RWMutex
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
			log.Printf("[DB] mkdir dir error: %v", err)
		}
	}

	// Pre-create file to avoid Windows permissions issues
	if f, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0666); err == nil {
		f.Close()
	} else {
		log.Printf("[DB] Pre-open file warning: %v", err)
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
		log.Printf("[DB] Warning: init sources failed: %v", err)
	}

	if err := s.initDefaultSettings(); err != nil {
		log.Printf("[DB] Warning: init settings failed: %v", err)
	}

	if err := s.initDefaultAdmin(); err != nil {
		log.Printf("[DB] Warning: init default admin failed: %v", err)
	}

	// Backfill the stable relative path for legacy tasks now that settings exist.
	// Must run after initDefaultSettings so the JWT secret / download dir are real
	// DB values rather than pre-cached defaults.
	if err := s.backfillTaskRelativePaths(); err != nil {
		log.Printf("[DB] Warning: backfill relative_path failed: %v", err)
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
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_created ON download_tasks(user_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_title ON download_tasks(title);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_priority ON download_tasks(priority DESC, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_pending_sched ON download_tasks(status, priority DESC, created_at ASC);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_user_title_ep ON download_tasks(user_id, title, episode);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_auto_merge ON download_tasks(auto_merge_batch_id);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_relative_path ON download_tasks(relative_path);`,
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
			log.Printf("[DB] Warning creating index: %v", err)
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

func (s *DB) initSources(jsonPath string) error {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM sources").Scan(&count)
	if err == nil && count > 0 {
		return nil // already populated
	}

	candidates := []string{
		jsonPath,
		"../ziyuanzu-cms-interfaces.json",
		"ziyuanzu-cms-interfaces.json",
	}

	var data []byte
	var readErr error
	for _, p := range candidates {
		if p == "" {
			continue
		}
		data, readErr = os.ReadFile(p)
		if readErr == nil {
			break
		}
	}

	if readErr != nil {
		return fmt.Errorf("could not find json source file: %w", readErr)
	}

	var rawSources []model.RawSource
	if err := json.Unmarshal(data, &rawSources); err != nil {
		return fmt.Errorf("failed to parse json sources: %w", err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO sources (id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, -1)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, item := range rawSources {
		cleanAPI := strings.TrimSpace(item.API)
		if cleanAPI == "" {
			continue
		}
		hash := md5.Sum([]byte(cleanAPI))
		id := hex.EncodeToString(hash[:8])

		catBytes, _ := json.Marshal(item.Categories)
		_, err := stmt.Exec(id, item.Name, cleanAPI, item.APIType, item.Speed, item.Uptime, item.TotalResources, string(catBytes))
		if err != nil {
			log.Printf("[DB] Insert source error %s: %v", item.Name, err)
		}
	}

	return tx.Commit()
}

func (s *DB) initDefaultSettings() error {
	defaults := map[string]string{
		"downloadDir":        "./downloads",
		"maxConcurrentTasks": "3",
		"maxThreadsPerTask":  "8",
		"enableFFmpeg":       "true",
		"ffmpegPath":         "ffmpeg",
		"allowRegistration":  "true",
		"jwtSecret":          uuid.New().String(),
		"maxDownloadSpeedMB": "0",
	}

	for k, v := range defaults {
		_, _ = s.db.Exec("INSERT OR IGNORE INTO settings (key, value) VALUES (?, ?)", k, v)
	}
	return nil
}

func (s *DB) initDefaultAdmin() error {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	if err == nil && count > 0 {
		return nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("admin123"), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	now := time.Now()
	_, err = s.db.Exec(`
		INSERT OR IGNORE INTO users (id, username, password_hash, role, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?)
	`, uuid.New().String(), "admin", string(hash), "admin", now, now)
	if err == nil {
		log.Printf("[DB] Initialized default administrator: admin (password: admin123)")
	}
	return err
}

// Sources operations

func (s *DB) GetAllSources(onlyEnabled bool) ([]model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query := "SELECT id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms, last_check_at FROM sources"
	if onlyEnabled {
		query += " WHERE enabled = 1"
	}
	query += " ORDER BY CASE WHEN latency_ms > 0 THEN 0 WHEN last_check_at IS NULL THEN 1 ELSE 2 END, latency_ms ASC, total_resources DESC"

	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Source
	for rows.Next() {
		var src model.Source
		var catStr sql.NullString
		var enabledInt int
		var lastCheck sql.NullTime

		err := rows.Scan(
			&src.ID,
			&src.Name,
			&src.API,
			&src.APIType,
			&src.Speed,
			&src.Uptime,
			&src.TotalResources,
			&catStr,
			&enabledInt,
			&src.LatencyMs,
			&lastCheck,
		)
		if err != nil {
			continue
		}
		src.Enabled = enabledInt == 1
		if lastCheck.Valid {
			src.LastCheckAt = lastCheck.Time
		}
		if catStr.Valid && catStr.String != "" {
			_ = json.Unmarshal([]byte(catStr.String), &src.Categories)
		}
		list = append(list, src)
	}
	return list, nil
}

func (s *DB) GetSourceByID(id string) (*model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var src model.Source
	var catStr sql.NullString
	var enabledInt int
	var lastCheck sql.NullTime

	err := s.db.QueryRow(`SELECT id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms, last_check_at 
		FROM sources WHERE id = ?`, id).Scan(
		&src.ID,
		&src.Name,
		&src.API,
		&src.APIType,
		&src.Speed,
		&src.Uptime,
		&src.TotalResources,
		&catStr,
		&enabledInt,
		&src.LatencyMs,
		&lastCheck,
	)
	if err != nil {
		return nil, err
	}
	src.Enabled = enabledInt == 1
	if lastCheck.Valid {
		src.LastCheckAt = lastCheck.Time
	}
	if catStr.Valid && catStr.String != "" {
		_ = json.Unmarshal([]byte(catStr.String), &src.Categories)
	}
	return &src, nil
}

func (s *DB) ToggleSource(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	val := 0
	if enabled {
		val = 1
	}
	_, err := s.db.Exec("UPDATE sources SET enabled = ? WHERE id = ?", val, id)
	return err
}

func (s *DB) BatchToggleSources(ids []string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) == 0 {
		return nil
	}

	val := 0
	if enabled {
		val = 1
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE sources SET enabled = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range ids {
		if _, err := stmt.Exec(val, id); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *DB) UpdateSourceLatency(id string, latencyMs int64, totalResources ...int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(totalResources) > 0 && totalResources[0] > 0 {
		_, err := s.db.Exec("UPDATE sources SET latency_ms = ?, total_resources = ?, last_check_at = ? WHERE id = ?", latencyMs, totalResources[0], time.Now(), id)
		return err
	}
	_, err := s.db.Exec("UPDATE sources SET latency_ms = ?, last_check_at = ? WHERE id = ?", latencyMs, time.Now(), id)
	return err
}

func (s *DB) AddSource(src model.Source) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if src.ID == "" {
		hash := md5.Sum([]byte(src.API))
		src.ID = hex.EncodeToString(hash[:8])
	}
	catBytes, _ := json.Marshal(src.Categories)
	enabledInt := 0
	if src.Enabled {
		enabledInt = 1
	}
	if src.LatencyMs == 0 {
		src.LatencyMs = -1
	}

	_, err := s.db.Exec(`
		INSERT OR REPLACE INTO sources (id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, src.ID, src.Name, src.API, src.APIType, src.Speed, src.Uptime, src.TotalResources, string(catBytes), enabledInt, src.LatencyMs)
	return err
}

func (s *DB) DeleteSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM sources WHERE id = ?", id)
	return err
}

func (s *DB) BatchDeleteSources(ids []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("DELETE FROM sources WHERE id = ?")
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	var affected int64
	for _, id := range ids {
		res, err := stmt.Exec(id)
		if err == nil {
			n, _ := res.RowsAffected()
			affected += n
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

func (s *DB) BatchDisableOfflineSources() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec("UPDATE sources SET enabled = 0 WHERE enabled = 1 AND last_check_at IS NOT NULL AND latency_ms <= 0")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SanitizeTaskErrorMsg strips HTML tags and truncates raw error logs to 300 characters
func SanitizeTaskErrorMsg(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	if strings.Contains(msg, "<") && strings.Contains(msg, ">") {
		re := regexp.MustCompile(`<[^>]*>`)
		msg = re.ReplaceAllString(msg, " ")
		msg = strings.Join(strings.Fields(msg), " ")
	}
	runes := []rune(msg)
	if len(runes) > 300 {
		return string(runes[:297]) + "..."
	}
	return msg
}

// Download Tasks operations

const taskQueryCols = `id, user_id, username, title, episode, source_name, source_url, file_path, temp_dir, status, priority, total_segments, downloaded_segments, total_bytes, speed_bytes_sec, progress, error_msg, auto_merge_batch_id, created_at, updated_at, relative_path`

func scanTaskRow(scanner interface{ Scan(...any) error }, downloadDir string) (*model.DownloadTask, error) {
	var t model.DownloadTask
	var errMsg sql.NullString
	var autoMergeID sql.NullString
	var relPath sql.NullString
	err := scanner.Scan(
		&t.ID,
		&t.UserID,
		&t.Username,
		&t.Title,
		&t.Episode,
		&t.SourceName,
		&t.SourceURL,
		&t.FilePath,
		&t.TempDir,
		&t.Status,
		&t.Priority,
		&t.TotalSegments,
		&t.DownloadedSegments,
		&t.TotalBytes,
		&t.SpeedBytesSec,
		&t.Progress,
		&errMsg,
		&autoMergeID,
		&t.CreatedAt,
		&t.UpdatedAt,
		&relPath,
	)
	if err != nil {
		return nil, err
	}
	if errMsg.Valid {
		t.ErrorMsg = errMsg.String
	}
	if autoMergeID.Valid {
		t.AutoMergeBatchID = autoMergeID.String
	}
	if relPath.Valid && strings.TrimSpace(relPath.String) != "" {
		t.RelativePath = relPath.String
	} else {
		// Legacy row written before relative_path was persisted.
		t.RelativePath = computeTaskRelativePath(t.FilePath, downloadDir)
	}
	return &t, nil
}

func (s *DB) SaveTask(task *model.DownloadTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	task.ErrorMsg = SanitizeTaskErrorMsg(task.ErrorMsg)
	if strings.TrimSpace(task.RelativePath) == "" {
		settings := s.getSettingsNoLock()
		task.RelativePath = computeTaskRelativePath(task.FilePath, settings.DownloadDir)
	}

	now := time.Now()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now

	_, err := s.db.Exec(`
		INSERT INTO download_tasks 
		(id, user_id, username, title, episode, source_name, source_url, file_path, relative_path, temp_dir, status, priority, total_segments, downloaded_segments, total_bytes, speed_bytes_sec, progress, error_msg, auto_merge_batch_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			user_id = excluded.user_id,
			username = excluded.username,
			title = excluded.title,
			episode = excluded.episode,
			source_name = excluded.source_name,
			source_url = excluded.source_url,
			file_path = excluded.file_path,
			relative_path = CASE WHEN excluded.relative_path != '' THEN excluded.relative_path ELSE download_tasks.relative_path END,
			temp_dir = excluded.temp_dir,
			status = excluded.status,
			priority = excluded.priority,
			total_segments = excluded.total_segments,
			downloaded_segments = excluded.downloaded_segments,
			total_bytes = excluded.total_bytes,
			speed_bytes_sec = excluded.speed_bytes_sec,
			progress = excluded.progress,
			error_msg = excluded.error_msg,
			auto_merge_batch_id = CASE WHEN excluded.auto_merge_batch_id != '' THEN excluded.auto_merge_batch_id ELSE download_tasks.auto_merge_batch_id END,
			updated_at = excluded.updated_at
	`, task.ID, task.UserID, task.Username, task.Title, task.Episode, task.SourceName, task.SourceURL, task.FilePath, task.RelativePath, task.TempDir,
		task.Status, task.Priority, task.TotalSegments, task.DownloadedSegments, task.TotalBytes, task.SpeedBytesSec,
		task.Progress, task.ErrorMsg, task.AutoMergeBatchID, task.CreatedAt, task.UpdatedAt)
	return err
}

// UpdateTaskProgress efficiently updates only download metrics without rebuilding secondary indexes
func (s *DB) UpdateTaskProgress(id string, status model.TaskStatus, progress float64, downloadedSegs int, totalSegs int, totalBytes int64, speed int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(`
		UPDATE download_tasks 
		SET status = ?, progress = ?, downloaded_segments = ?, total_segments = ?, total_bytes = ?, speed_bytes_sec = ?, updated_at = ?
		WHERE id = ?
	`, status, progress, downloadedSegs, totalSegs, totalBytes, speed, time.Now(), id)
	return err
}

// BatchUpdateTaskProgress updates download metrics for multiple tasks in a single SQLite transaction,
// reducing N disk fsync flushes to a single atomic flush.
func (s *DB) BatchUpdateTaskProgress(tasks []*model.DownloadTask) error {
	if len(tasks) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		UPDATE download_tasks 
		SET status = ?, progress = ?, downloaded_segments = ?, total_segments = ?, total_bytes = ?, speed_bytes_sec = ?, updated_at = ?
		WHERE id = ?
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, t := range tasks {
		if _, err := stmt.Exec(t.Status, t.Progress, t.DownloadedSegments, t.TotalSegments, t.TotalBytes, t.SpeedBytesSec, now, t.ID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// BatchUpdateTaskMetrics persists live download metrics without touching the status
// column. It is used by the 5-second speed ticker: persisting a stale status snapshot
// could otherwise overwrite a concurrent pause/failure with an outdated "downloading".
func (s *DB) BatchUpdateTaskMetrics(tasks []*model.DownloadTask) error {
	if len(tasks) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		UPDATE download_tasks 
		SET progress = ?, downloaded_segments = ?, total_segments = ?, total_bytes = ?, speed_bytes_sec = ?, updated_at = ?
		WHERE id = ?
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, t := range tasks {
		if _, err := stmt.Exec(t.Progress, t.DownloadedSegments, t.TotalSegments, t.TotalBytes, t.SpeedBytesSec, now, t.ID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// BatchSaveTasks inserts or updates multiple download tasks in a single SQLite transaction using UPSERT,
// reducing fsync overhead from N disk flushes to a single atomic flush without index rebuilding thrashing.
func (s *DB) BatchSaveTasks(tasks []*model.DownloadTask) error {
	if len(tasks) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.getSettingsNoLock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO download_tasks 
		(id, user_id, username, title, episode, source_name, source_url, file_path, relative_path, temp_dir, status, priority, total_segments, downloaded_segments, total_bytes, speed_bytes_sec, progress, error_msg, auto_merge_batch_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			user_id = excluded.user_id,
			username = excluded.username,
			title = excluded.title,
			episode = excluded.episode,
			source_name = excluded.source_name,
			source_url = excluded.source_url,
			file_path = excluded.file_path,
			relative_path = CASE WHEN excluded.relative_path != '' THEN excluded.relative_path ELSE download_tasks.relative_path END,
			temp_dir = excluded.temp_dir,
			status = excluded.status,
			priority = excluded.priority,
			total_segments = excluded.total_segments,
			downloaded_segments = excluded.downloaded_segments,
			total_bytes = excluded.total_bytes,
			speed_bytes_sec = excluded.speed_bytes_sec,
			progress = excluded.progress,
			error_msg = excluded.error_msg,
			auto_merge_batch_id = CASE WHEN excluded.auto_merge_batch_id != '' THEN excluded.auto_merge_batch_id ELSE download_tasks.auto_merge_batch_id END,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, task := range tasks {
		task.ErrorMsg = SanitizeTaskErrorMsg(task.ErrorMsg)
		if strings.TrimSpace(task.RelativePath) == "" {
			task.RelativePath = computeTaskRelativePath(task.FilePath, settings.DownloadDir)
		}
		if task.CreatedAt.IsZero() {
			task.CreatedAt = now
		}
		task.UpdatedAt = now
		if _, err := stmt.Exec(
			task.ID, task.UserID, task.Username, task.Title, task.Episode, task.SourceName, task.SourceURL, task.FilePath, task.RelativePath, task.TempDir,
			task.Status, task.Priority, task.TotalSegments, task.DownloadedSegments, task.TotalBytes, task.SpeedBytesSec,
			task.Progress, task.ErrorMsg, task.AutoMergeBatchID, task.CreatedAt, task.UpdatedAt,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// backfillTaskRelativePaths persists relative_path for legacy rows so playback URLs stay
// stable even if the administrator later changes the download root directory.
func (s *DB) backfillTaskRelativePaths() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.getSettingsFromDB()
	if err != nil {
		// Never persist relative paths computed from fallback settings.
		return fmt.Errorf("read settings for relative_path backfill: %w", err)
	}

	rows, err := s.db.Query("SELECT id, file_path FROM download_tasks WHERE relative_path IS NULL OR relative_path = ''")
	if err != nil {
		return err
	}

	type relUpdate struct {
		id  string
		rel string
	}
	var updates []relUpdate
	for rows.Next() {
		var id, filePath string
		if scanErr := rows.Scan(&id, &filePath); scanErr != nil {
			continue
		}
		if rel := computeTaskRelativePath(filePath, settings.DownloadDir); rel != "" {
			updates = append(updates, relUpdate{id: id, rel: rel})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(updates) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE download_tasks SET relative_path = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, u := range updates {
		if _, err := stmt.Exec(u.rel, u.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FindTaskByStoredRelativePath resolves a task by its persisted relative path. It is used
// by the media handler as a fallback when the configured download root changed after the
// file was written, so previously completed videos remain playable without moving files.
// Empty userID means "any user" (admin only callers).
func (s *DB) FindTaskByStoredRelativePath(relPath, userID string) (*model.DownloadTask, error) {
	cleanRel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath))), "./")
	if cleanRel == "" || cleanRel == "." {
		return nil, sql.ErrNoRows
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	settings := s.getSettingsNoLock()
	var row *sql.Row
	if userID != "" {
		row = s.db.QueryRow("SELECT "+taskQueryCols+" FROM download_tasks WHERE user_id = ? AND relative_path = ? LIMIT 1", userID, cleanRel)
	} else {
		row = s.db.QueryRow("SELECT "+taskQueryCols+" FROM download_tasks WHERE relative_path = ? LIMIT 1", cleanRel)
	}
	return scanTaskRow(row, settings.DownloadDir)
}

func computeTaskRelativePath(filePath, baseDir string) string {
	cleanPath := strings.TrimSpace(filePath)
	if cleanPath == "" {
		return ""
	}
	absBase, _ := filepath.Abs(baseDir)
	absFile, _ := filepath.Abs(cleanPath)
	if rel, err := filepath.Rel(absBase, absFile); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(cleanPath)
}

// GetPendingTasks queries only pending tasks ordered by priority and creation time using SQLite indices,
// preventing heavy full-table scans during frequent task scheduling.
func (s *DB) GetPendingTasks(limit int) ([]*model.DownloadTask, error) {
	if limit <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks 
		WHERE status = 'pending' 
		ORDER BY priority DESC, created_at ASC 
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

func (s *DB) GetAllTasks() ([]*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT ` + taskQueryCols + ` 
		FROM download_tasks ORDER BY priority DESC, created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

func (s *DB) GetTasksByUser(userID string) ([]*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks WHERE user_id = ? ORDER BY priority DESC, created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

// GetTasksFiltered retrieves tasks with optional filtering by status, keyword, and user, supporting pagination
// Pagination bounds for the task list. The page size cap keeps a single request
// from serialising an arbitrarily large slice of the download_tasks table.
const (
	maxTaskPageSize = 500
	maxTaskPage     = 100000
)

func (s *DB) GetTasksFiltered(userID, status, keyword string, page, limit int) ([]*model.DownloadTask, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var whereClauses []string
	var args []any

	if userID != "" {
		whereClauses = append(whereClauses, "user_id = ?")
		args = append(args, userID)
	}

	if status == "active" {
		whereClauses = append(whereClauses, "status IN ('downloading', 'merging', 'pending')")
	} else if status != "" {
		whereClauses = append(whereClauses, "status = ?")
		args = append(args, status)
	}

	if kw := strings.TrimSpace(keyword); kw != "" {
		kwPattern := "%" + escapeSQLLike(kw) + "%"
		whereClauses = append(whereClauses, "(title LIKE ? ESCAPE '\\' OR episode LIKE ? ESCAPE '\\' OR source_name LIKE ? ESCAPE '\\')")
		args = append(args, kwPattern, kwPattern, kwPattern)
	}

	whereSQL := ""
	if len(whereClauses) > 0 {
		whereSQL = "WHERE " + strings.Join(whereClauses, " AND ")
	}

	var total int
	countSQL := "SELECT COUNT(*) FROM download_tasks " + whereSQL
	if err := s.db.QueryRow(countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Clamp client-supplied pagination before it reaches SQL: an unbounded limit
	// loads the whole table into memory and (page-1)*limit overflows int on absurd
	// inputs, which SQLite then interprets as "no limit at all".
	if page < 1 {
		page = 1
	}
	if page > maxTaskPage {
		page = maxTaskPage
	}
	querySQL := "SELECT " + taskQueryCols + " FROM download_tasks " + whereSQL + " ORDER BY priority DESC, created_at DESC"
	if limit > 0 {
		if limit > maxTaskPageSize {
			limit = maxTaskPageSize
		}
		offset := (page - 1) * limit
		querySQL += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}

	rows, err := s.db.Query(querySQL, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, total, nil
}

type TaskCountsSummary struct {
	All         int `json:"all"`
	Downloading int `json:"downloading"`
	Completed   int `json:"completed"`
	Failed      int `json:"failed"`
	Other       int `json:"other"`
}

// GetTaskCounts returns status summary counts for all tabs in a single lightweight query
func (s *DB) GetTaskCounts(userID string) (TaskCountsSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var summary TaskCountsSummary
	query := "SELECT status, COUNT(*) FROM download_tasks"
	var args []any
	if userID != "" {
		query += " WHERE user_id = ?"
		args = append(args, userID)
	}
	query += " GROUP BY status"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return summary, err
	}
	defer rows.Close()

	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return summary, err
		}
		summary.All += count
		switch model.TaskStatus(status) {
		case model.StatusDownloading, model.StatusMerging:
			summary.Downloading += count
		case model.StatusCompleted:
			summary.Completed += count
		case model.StatusFailed:
			summary.Failed += count
		case model.StatusPaused, model.StatusPending:
			summary.Other += count
		}
	}
	return summary, nil
}

// CountUnfinishedTasks counts tasks that are not completed. Switching DownloadDir is only
// safe when this is zero: pending/paused/failed tasks keep their original absolute
// FilePath/TempDir and would resume into the old root, leaving temp dirs the new root's
// cleaner can never see.
func (s *DB) CountUnfinishedTasks() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM download_tasks WHERE status <> ?", string(model.StatusCompleted)).Scan(&count)
	return count, err
}

func (s *DB) getTaskByIDNoLock(id string) (*model.DownloadTask, error) {
	settings := s.getSettingsNoLock()
	row := s.db.QueryRow(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks WHERE id = ?
	`, id)
	return scanTaskRow(row, settings.DownloadDir)
}

// GetTasksByAutoMergeBatchID finds all download tasks assigned to a specific batch
func (s *DB) GetTasksByAutoMergeBatchID(batchID string) ([]*model.DownloadTask, error) {
	if batchID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks 
		WHERE auto_merge_batch_id = ? 
		ORDER BY created_at ASC
	`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

// ClearAutoMergeBatchID clears the batch ID to prevent duplicate automatic merges
func (s *DB) ClearAutoMergeBatchID(batchID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE download_tasks SET auto_merge_batch_id = '' WHERE auto_merge_batch_id = ?", batchID)
	return err
}

// RestoreAutoMergeBatchID re-associates the given tasks with a batch after an automatic
// merge failed. ClaimAutoMergeBatch clears the IDs up front to atomically prevent
// duplicate merges, so a failure must put them back or the batch is lost forever.
func (s *DB) RestoreAutoMergeBatchID(batchID string, taskIDs []string) error {
	if batchID == "" || len(taskIDs) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE download_tasks SET auto_merge_batch_id = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range taskIDs {
		if _, err := stmt.Exec(batchID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var (
	epRegexPrefixed = regexp.MustCompile(`(?i)(?:第|ep|e)\s*(\d+)`)
	epRegexGeneral  = regexp.MustCompile(`(\d+)`)
	resolutionRegex = regexp.MustCompile(`(?i)(?:1080|720|2160|480|360|4k|2k)[pP]?`)
	epRegexChinese  = regexp.MustCompile(`(?i)(?:第\s*([零一二两三四五六七八九十百千]+)(?:\s*(?:集|话|期|回))?|([零一二两三四五六七八九十百千]+)\s*(?:集|话|期|回))`)
)

func parseChineseNumber(s string) int {
	if s == "" {
		return -1
	}
	chineseDigits := map[rune]int{
		'零': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}

	total := 0
	curr := 0
	hasUnit := false

	for _, r := range s {
		if d, ok := chineseDigits[r]; ok {
			curr = d
		} else if r == '十' {
			hasUnit = true
			if curr == 0 {
				curr = 1
			}
			total += curr * 10
			curr = 0
		} else if r == '百' {
			hasUnit = true
			total += curr * 100
			curr = 0
		} else if r == '千' {
			hasUnit = true
			total += curr * 1000
			curr = 0
		} else {
			return -1
		}
	}
	total += curr
	if total == 0 && !hasUnit && s != "零" {
		return -1
	}
	return total
}

func extractEpisodeNumber(ep string) int {
	if m := epRegexPrefixed.FindStringSubmatch(ep); len(m) > 1 {
		if val, err := strconv.Atoi(m[1]); err == nil {
			return val
		}
	}
	if m := epRegexChinese.FindStringSubmatch(ep); len(m) > 0 {
		cnStr := m[1]
		if cnStr == "" && len(m) > 2 {
			cnStr = m[2]
		}
		if val := parseChineseNumber(cnStr); val >= 0 {
			return val
		}
	}
	clean := resolutionRegex.ReplaceAllString(ep, "")
	if m := epRegexGeneral.FindStringSubmatch(clean); len(m) > 1 {
		if val, err := strconv.Atoi(m[1]); err == nil {
			return val
		}
	}
	return -1
}

func escapeSQLLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// ClaimAutoMergeBatch atomically checks if all tasks for a batch are completed,
// clears the batch ID in an exclusive transaction to prevent concurrent dual triggers,
// and returns the completed task IDs sorted naturally by episode order.
// When userID is non-empty the batch is scoped to that owner, so a batch id leaked by
// one user cannot be claimed by another.
func (s *DB) ClaimAutoMergeBatch(batchID, userID string) (taskIDs []string, claimed bool, err error) {
	if batchID == "" {
		return nil, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// The batch id is supplied by the client when tasks are created, so it must never
	// be trusted to identify a merge group on its own: scope every query to the owner.
	// Without this, a user who learns another user's batch id can claim it and merge
	// other people's episodes into their own folder.
	batchWhere := "auto_merge_batch_id = ?"
	batchArgs := []any{batchID}
	if userID != "" {
		batchWhere += " AND user_id = ?"
		batchArgs = append(batchArgs, userID)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	// Query all tasks belonging to this batch
	rows, err := tx.Query(`
		SELECT id, episode, created_at, status 
		FROM download_tasks 
		WHERE `+batchWhere+`
		ORDER BY created_at ASC
	`, batchArgs...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	type batchItem struct {
		id        string
		episode   string
		createdAt time.Time
	}

	var items []batchItem
	allCompleted := true
	for rows.Next() {
		var item batchItem
		var status string
		if err := rows.Scan(&item.id, &item.episode, &item.createdAt, &status); err != nil {
			return nil, false, err
		}
		items = append(items, item)
		if model.TaskStatus(status) != model.StatusCompleted {
			allCompleted = false
		}
	}
	rows.Close()

	if len(items) < 2 || !allCompleted {
		// Not all completed or batch has fewer than 2 episodes
		return nil, false, nil
	}

	// Atomically clear the batch ID in this transaction
	res, err := tx.Exec("UPDATE download_tasks SET auto_merge_batch_id = '' WHERE "+batchWhere, batchArgs...)
	if err != nil {
		return nil, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return nil, false, nil
	}

	if err := tx.Commit(); err != nil {
		return nil, false, err
	}

	// Natural sort by episode number, falling back to creation time and raw episode name
	sort.SliceStable(items, func(i, j int) bool {
		numI := extractEpisodeNumber(items[i].episode)
		numJ := extractEpisodeNumber(items[j].episode)
		if numI >= 0 && numJ >= 0 && numI != numJ {
			return numI < numJ
		}
		if !items[i].createdAt.Equal(items[j].createdAt) {
			return items[i].createdAt.Before(items[j].createdAt)
		}
		return items[i].episode < items[j].episode
	})

	var ids []string
	for _, it := range items {
		ids = append(ids, it.id)
	}

	return ids, true, nil
}

func (s *DB) GetTaskByID(id string) (*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getTaskByIDNoLock(id)
}

// GetActiveTaskByUserTitleEpisode finds an active (pending, downloading, merging) download task for the given user, title, and episode.
func (s *DB) GetActiveTaskByUserTitleEpisode(userID, title, episode string) (*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var id string
	err := s.db.QueryRow(`
		SELECT id FROM download_tasks 
		WHERE user_id = ? AND title = ? AND episode = ? AND status IN ('pending', 'downloading', 'merging')
		ORDER BY created_at DESC
		LIMIT 1
	`, userID, title, episode).Scan(&id)
	if err != nil {
		return nil, err
	}

	return s.getTaskByIDNoLock(id)
}

func (s *DB) IsTaskFileOwnedByUser(relPath string, userID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	cleanRel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath))), "./")
	cleanRelBS := filepath.FromSlash(cleanRel)

	// Exact matches only. The previous LIKE suffix match was case-insensitive for ASCII
	// and, combined with case-sensitive usernames, could let a user pass the ownership
	// check for another user's path on case-insensitive filesystems.
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM download_tasks 
		WHERE user_id = ? AND (
			relative_path = ?
			OR file_path = ?
			OR file_path = ?
		)
	`, userID, cleanRel, cleanRel, cleanRelBS).Scan(&count)
	return count > 0, err
}

func (s *DB) DeleteTask(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM download_tasks WHERE id = ?", id)
	return err
}

// BatchDeleteTasks deletes multiple tasks in a single atomic SQLite transaction
func (s *DB) BatchDeleteTasks(ids []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("DELETE FROM download_tasks WHERE id = ?")
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	var affected int64
	for _, id := range ids {
		res, err := stmt.Exec(id)
		if err == nil {
			n, _ := res.RowsAffected()
			affected += n
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

func (s *DB) SetTaskPriority(id string, priority int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE download_tasks SET priority = ?, updated_at = ? WHERE id = ?", priority, time.Now(), id)
	return err
}

func (s *DB) GetMaxTaskPriority() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var maxVal sql.NullInt64
	err := s.db.QueryRow("SELECT MAX(priority) FROM download_tasks").Scan(&maxVal)
	if err != nil || !maxVal.Valid {
		return 0, err
	}
	return int(maxVal.Int64), nil
}

// Settings operations

// fallbackJWTSecret is used only when the settings table cannot be read. It is random
// per process so a transient DATABASE error can never degrade token signing to a
// publicly known constant.
var fallbackJWTSecret = uuid.New().String()

func (s *DB) getSettingsFromDB() (model.Settings, error) {
	settings := model.Settings{
		DownloadDir:        "./downloads",
		MaxConcurrentTasks: 3,
		MaxThreadsPerTask:  8,
		EnableFFmpeg:       true,
		FFmpegPath:         "ffmpeg",
		AllowRegistration:  true,
		JWTSecret:          fallbackJWTSecret,
	}

	rows, err := s.db.Query("SELECT key, value FROM settings")
	if err != nil {
		return settings, err
	}
	defer rows.Close()

	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return settings, err
		}
		switch k {
		case "downloadDir":
			settings.DownloadDir = v
		case "maxConcurrentTasks":
			var val int
			fmt.Sscanf(v, "%d", &val)
			if val > 0 {
				settings.MaxConcurrentTasks = val
			}
		case "maxThreadsPerTask":
			var val int
			fmt.Sscanf(v, "%d", &val)
			if val > 0 {
				settings.MaxThreadsPerTask = val
			}
		case "enableFFmpeg":
			settings.EnableFFmpeg = v == "true" || v == "1"
		case "ffmpegPath":
			settings.FFmpegPath = v
		case "allowRegistration":
			settings.AllowRegistration = v == "true" || v == "1"
		case "jwtSecret":
			if strings.TrimSpace(v) != "" {
				settings.JWTSecret = strings.TrimSpace(v)
			}
		case "minFreeDiskGB":
			var val int
			fmt.Sscanf(v, "%d", &val)
			if val > 0 {
				settings.MinFreeDiskGB = val
			}
		case "maxDownloadSpeedMB":
			var val float64
			fmt.Sscanf(v, "%f", &val)
			if val >= 0 {
				settings.MaxDownloadSpeedMB = val
			}
		}
	}
	if err := rows.Err(); err != nil {
		return settings, err
	}
	if settings.MinFreeDiskGB <= 0 {
		settings.MinFreeDiskGB = 1
	}
	return settings, nil
}

func (s *DB) getSettingsNoLock() model.Settings {
	s.settingsMu.RLock()
	if s.cachedSettings != nil {
		defer s.settingsMu.RUnlock()
		return *s.cachedSettings
	}
	s.settingsMu.RUnlock()

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.cachedSettings != nil {
		return *s.cachedSettings
	}
	settings, err := s.getSettingsFromDB()
	if err != nil {
		// Do NOT cache the fallback: a transient SQLITE_BUSY/IO error must not pin
		// defaults (including the fallback JWT secret) for the process lifetime.
		log.Printf("[DB] settings read failed, using uncached fallback: %v", err)
		return settings
	}
	s.cachedSettings = &settings
	return settings
}

func (s *DB) GetSettings() (model.Settings, error) {
	return s.getSettingsNoLock(), nil
}

func (s *DB) SaveSettings(settings model.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	minGB := settings.MinFreeDiskGB
	if minGB <= 0 {
		minGB = 1
	}

	pairs := map[string]string{
		"downloadDir":        settings.DownloadDir,
		"maxConcurrentTasks": fmt.Sprintf("%d", settings.MaxConcurrentTasks),
		"maxThreadsPerTask":  fmt.Sprintf("%d", settings.MaxThreadsPerTask),
		"enableFFmpeg":       fmt.Sprintf("%t", settings.EnableFFmpeg),
		"ffmpegPath":         settings.FFmpegPath,
		"allowRegistration":  fmt.Sprintf("%t", settings.AllowRegistration),
		"jwtSecret":          settings.JWTSecret,
		"minFreeDiskGB":      fmt.Sprintf("%d", minGB),
		"maxDownloadSpeedMB": fmt.Sprintf("%.2f", settings.MaxDownloadSpeedMB),
	}

	stmt, err := tx.Prepare("INSERT OR REPLACE INTO settings (key, value) VALUES (?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for k, v := range pairs {
		if _, err := stmt.Exec(k, v); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	// Invalidate and update in-memory settings cache atomically
	s.settingsMu.Lock()
	s.cachedSettings = &settings
	s.settingsMu.Unlock()

	return nil
}

// User CRUD operations

func (s *DB) CreateUser(u *model.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if u.ID == "" {
		u.ID = uuid.New().String()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now

	_, err := s.db.Exec(`
		INSERT INTO users (id, username, password_hash, role, status, token_version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, u.ID, u.Username, u.PasswordHash, string(u.Role), u.Status, u.TokenVersion, u.CreatedAt, u.UpdatedAt)
	return err
}

// CreateFirstUserIfEmpty inserts u as the first administrator only when the users
// table is still empty. Registration used to do CountUsers-then-CreateUser, so two
// concurrent registrations could both observe 0 users and both be promoted to admin.
// Keeping the count and the insert in one serialized transaction closes that window.
func (s *DB) CreateFirstUserIfEmpty(u *model.User) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}

	now := time.Now()
	if u.ID == "" {
		u.ID = uuid.New().String()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	u.Role = model.RoleAdmin

	if _, err := tx.Exec(`
		INSERT INTO users (id, username, password_hash, role, status, token_version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, u.ID, u.Username, u.PasswordHash, string(u.Role), u.Status, u.TokenVersion, u.CreatedAt, u.UpdatedAt); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *DB) GetUserByID(id string) (*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var u model.User
	var role string
	err := s.db.QueryRow(`
		SELECT id, username, password_hash, role, status, token_version, created_at, updated_at 
		FROM users WHERE id = ?
	`, id).Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	u.Role = model.UserRole(role)
	return &u, nil
}

func (s *DB) GetUserByUsername(username string) (*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var u model.User
	var role string
	err := s.db.QueryRow(`
		SELECT id, username, password_hash, role, status, token_version, created_at, updated_at 
		FROM users WHERE username = ? COLLATE NOCASE
	`, username).Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	u.Role = model.UserRole(role)
	return &u, nil
}

func (s *DB) GetAllUsers() ([]*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT id, username, password_hash, role, status, token_version, created_at, updated_at 
		FROM users ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*model.User
	for rows.Next() {
		var u model.User
		var role string
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt); err != nil {
			continue
		}
		u.Role = model.UserRole(role)
		users = append(users, &u)
	}
	return users, nil
}

func (s *DB) CountUsers() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	return count, err
}

func (s *DB) UpdateUserStatus(id string, status int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE users SET status = ?, updated_at = ? WHERE id = ?", status, time.Now(), id)
	return err
}

func (s *DB) UpdateUserRole(id string, role model.UserRole) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE users SET role = ?, updated_at = ? WHERE id = ?", string(role), time.Now(), id)
	return err
}

func (s *DB) UpdateUserPassword(id string, passwordHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Bumping token_version revokes every JWT issued before this password change.
	_, err := s.db.Exec("UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ? WHERE id = ?", passwordHash, time.Now(), id)
	return err
}

func (s *DB) DeleteUser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM download_tasks WHERE user_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM watch_history WHERE user_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
		return err
	}

	return tx.Commit()
}

var serverStartTime = time.Now()

func (s *DB) GetAdminStats() (*model.AdminStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var stats model.AdminStats

	_ = s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&stats.TotalUsers)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM users WHERE status = 1").Scan(&stats.ActiveUsers)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM sources").Scan(&stats.TotalSources)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM sources WHERE enabled = 1").Scan(&stats.EnabledSources)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM download_tasks").Scan(&stats.TotalTasks)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM download_tasks WHERE status IN ('downloading', 'merging')").Scan(&stats.ActiveTasks)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM download_tasks WHERE status = 'completed'").Scan(&stats.CompletedTasks)

	var totalBytes sql.NullInt64
	_ = s.db.QueryRow("SELECT SUM(total_bytes) FROM download_tasks WHERE status = 'completed'").Scan(&totalBytes)
	if totalBytes.Valid {
		stats.TotalStorageBytes = totalBytes.Int64
	}

	stats.UptimeSeconds = int64(time.Since(serverStartTime).Seconds())
	stats.Goroutines = runtime.NumGoroutine()

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	stats.MemoryAllocMB = float64(m.Alloc) / (1024 * 1024)

	return &stats, nil
}

func (s *DB) startWALMaintenance(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = s.CheckpointWAL()
		case <-s.closeChan:
			return
		}
	}
}

func (s *DB) CheckpointWAL() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec("PRAGMA wal_checkpoint(PASSIVE);")
	if err != nil {
		return err
	}

	// Automatic maintenance: check freelist page count and truncate WAL if excessive
	var freelistCount int
	if rowErr := s.db.QueryRow("PRAGMA freelist_count;").Scan(&freelistCount); rowErr == nil {
		if freelistCount > 600 {
			_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
		}
	}
	return nil
}

// BackupTo generates a completely consistent snapshot database file at destPath using SQLite's atomic VACUUM INTO
func (s *DB) BackupTo(destPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	escapedPath := filepath.ToSlash(destPath)
	escapedPath = strings.ReplaceAll(escapedPath, "'", "''")

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(100*(1<<attempt)) * time.Millisecond)
		}
		// Ensure destination file does not exist beforehand (VACUUM INTO fails if target file exists)
		_ = os.Remove(destPath)

		_, _ = s.db.Exec("PRAGMA busy_timeout = 10000;")
		_, err := s.db.Exec(fmt.Sprintf("VACUUM INTO '%s';", escapedPath))
		if err == nil {
			return nil
		}
		lastErr = err
		lowerMsg := strings.ToLower(err.Error())
		if !strings.Contains(lowerMsg, "locked") && !strings.Contains(lowerMsg, "busy") {
			break
		}
	}

	// Fallback for older environments or persistent lock: flush WAL to main DB and copy
	_ = os.Remove(destPath)
	_, _ = s.db.Exec("PRAGMA busy_timeout = 10000;")
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	input, readErr := os.ReadFile(s.dbPath)
	if readErr != nil {
		return fmt.Errorf("vacuum into failed: %w, fallback read error: %v", lastErr, readErr)
	}
	if writeErr := os.WriteFile(destPath, input, 0644); writeErr != nil {
		return fmt.Errorf("vacuum into failed: %w, fallback write error: %v", lastErr, writeErr)
	}
	return nil
}

type VacuumResult struct {
	BytesBefore      int64  `json:"bytesBefore"`
	BytesAfter       int64  `json:"bytesAfter"`
	FreedBytes       int64  `json:"freedBytes"`
	SizeBeforeFormat string `json:"sizeBeforeFormat"`
	SizeAfterFormat  string `json:"sizeAfterFormat"`
	FreedFormat      string `json:"freedFormat"`
}

// VacuumDB reclaims unallocated database freelist pages and shrinks SQLite file size
func (s *DB) VacuumDB() (*VacuumResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var sizeBefore int64
	if fi, err := os.Stat(s.dbPath); err == nil {
		sizeBefore = fi.Size()
	}

	// 1. Truncate and merge pending WAL logs into main database
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")

	// 2. Reclaim free space and optimize B-Tree pages
	if _, err := s.db.Exec("VACUUM;"); err != nil {
		return nil, fmt.Errorf("sqlite vacuum failed: %w", err)
	}

	var sizeAfter int64
	if fi, err := os.Stat(s.dbPath); err == nil {
		sizeAfter = fi.Size()
	}

	freed := sizeBefore - sizeAfter
	if freed < 0 {
		freed = 0
	}

	formatBytes := func(b int64) string {
		if b < 1024 {
			return fmt.Sprintf("%d B", b)
		} else if b < 1024*1024 {
			return fmt.Sprintf("%.2f KB", float64(b)/1024)
		} else if b < 1024*1024*1024 {
			return fmt.Sprintf("%.2f MB", float64(b)/(1024*1024))
		}
		return fmt.Sprintf("%.2f GB", float64(b)/(1024*1024*1024))
	}

	return &VacuumResult{
		BytesBefore:      sizeBefore,
		BytesAfter:       sizeAfter,
		FreedBytes:       freed,
		SizeBeforeFormat: formatBytes(sizeBefore),
		SizeAfterFormat:  formatBytes(sizeAfter),
		FreedFormat:      formatBytes(freed),
	}, nil
}

// SaveWatchHistory inserts or updates user watch progress
func (s *DB) SaveWatchHistory(item *model.WatchHistory) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if item.ID == "" {
		item.ID = uuid.New().String()
	}
	item.UpdatedAt = now

	_, err := s.db.Exec(`
		INSERT INTO watch_history (id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, video_title, episode_name) DO UPDATE SET
			source_name = excluded.source_name,
			progress_seconds = excluded.progress_seconds,
			duration_seconds = excluded.duration_seconds,
			poster = CASE WHEN excluded.poster != '' THEN excluded.poster ELSE watch_history.poster END,
			updated_at = excluded.updated_at`,
		item.ID, item.UserID, item.VideoTitle, item.EpisodeName, item.SourceName, item.ProgressSeconds, item.DurationSeconds, item.Poster, item.UpdatedAt,
	)
	if err != nil {
		return err
	}

	// LRU Eviction: Keep at most 150 history records per user to prevent unbounded table growth
	_, _ = s.db.Exec(`
		DELETE FROM watch_history 
		WHERE user_id = ? AND id NOT IN (
			SELECT id FROM watch_history 
			WHERE user_id = ? 
			ORDER BY updated_at DESC 
			LIMIT 150
		)`, item.UserID, item.UserID)

	return nil
}

// GetWatchHistory retrieves latest watch history records for a user, deduplicating episodes of the same video title.
func (s *DB) GetWatchHistory(userID string, limit int) ([]*model.WatchHistory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	rows, err := s.db.Query(`
		SELECT id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at
		FROM (
			SELECT id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at,
			       ROW_NUMBER() OVER (PARTITION BY video_title ORDER BY updated_at DESC) as rn
			FROM watch_history
			WHERE user_id = ?
		)
		WHERE rn = 1
		ORDER BY updated_at DESC
		LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*model.WatchHistory
	for rows.Next() {
		var h model.WatchHistory
		if err := rows.Scan(&h.ID, &h.UserID, &h.VideoTitle, &h.EpisodeName, &h.SourceName, &h.ProgressSeconds, &h.DurationSeconds, &h.Poster, &h.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &h)
	}
	return list, nil
}

// GetVideoWatchHistory retrieves watch history for a specific video
func (s *DB) GetVideoWatchHistory(userID, videoTitle string) ([]*model.WatchHistory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at
		FROM watch_history
		WHERE user_id = ? AND video_title = ?
		ORDER BY updated_at DESC`, userID, videoTitle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*model.WatchHistory
	for rows.Next() {
		var h model.WatchHistory
		if err := rows.Scan(&h.ID, &h.UserID, &h.VideoTitle, &h.EpisodeName, &h.SourceName, &h.ProgressSeconds, &h.DurationSeconds, &h.Poster, &h.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &h)
	}
	return list, nil
}

// DeleteWatchHistory removes watch history for a drama by its record ID. It reports
// whether any row was deleted so the caller can answer 404 instead of pretending that a
// nonexistent record was removed.
func (s *DB) DeleteWatchHistory(userID, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Find the video_title associated with this entry so all episode history for this drama is removed together
	var videoTitle string
	var res sql.Result
	err := s.db.QueryRow("SELECT video_title FROM watch_history WHERE user_id = ? AND id = ?", userID, id).Scan(&videoTitle)
	if err == nil && videoTitle != "" {
		res, err = s.db.Exec("DELETE FROM watch_history WHERE user_id = ? AND video_title = ?", userID, videoTitle)
	} else {
		res, err = s.db.Exec("DELETE FROM watch_history WHERE user_id = ? AND id = ?", userID, id)
	}
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// ClearWatchHistory removes all watch history entries for a user
func (s *DB) ClearWatchHistory(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM watch_history WHERE user_id = ?", userID)
	return err
}

// CleanOldWatchHistory removes watch history older than given days across all users
func (s *DB) CleanOldWatchHistory(days int) (int64, error) {
	if days <= 0 {
		days = 90
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().AddDate(0, 0, -days)
	res, err := s.db.Exec("DELETE FROM watch_history WHERE updated_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
