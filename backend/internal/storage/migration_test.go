package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// TestLegacyDatabaseMigration verifies that an existing pre-upgrade database gets the
// new columns/indexes without losing data, and that relative_path/token_version are
// backfilled correctly.
func TestLegacyDatabaseMigration(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "legacy.db")

	legacy, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy DB failed: %v", err)
	}
	now := time.Now()
	stmts := []string{
		`CREATE TABLE users (
			id TEXT PRIMARY KEY,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'user',
			status INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME,
			updated_at DATETIME
		);`,
		`CREATE TABLE download_tasks (
			id TEXT PRIMARY KEY,
			user_id TEXT DEFAULT '',
			username TEXT DEFAULT '',
			title TEXT NOT NULL,
			episode TEXT NOT NULL,
			source_name TEXT NOT NULL,
			source_url TEXT NOT NULL,
			file_path TEXT NOT NULL,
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
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);`,
	}
	for _, stmt := range stmts {
		if _, err := legacy.Exec(stmt); err != nil {
			t.Fatalf("create legacy schema failed: %v", err)
		}
	}
	downloadDir := filepath.Join(root, "downloads")
	filePath := filepath.Join(downloadDir, "alice", "Show", "Show - EP01.mp4")
	if _, err := legacy.Exec(
		`INSERT INTO users (id, username, password_hash, role, status, created_at, updated_at) VALUES (?, ?, ?, ?, 1, ?, ?)`,
		"user-alice", "Alice", "hash", "user", now, now,
	); err != nil {
		t.Fatalf("insert legacy user failed: %v", err)
	}
	if _, err := legacy.Exec(
		`INSERT INTO download_tasks (id, user_id, username, title, episode, source_name, source_url, file_path, temp_dir, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"task-legacy", "user-alice", "Alice", "Show", "EP01", "src", "https://example.com/a.m3u8",
		filePath, filepath.Join(downloadDir, ".temp", "task-legacy"), "completed", now, now,
	); err != nil {
		t.Fatalf("insert legacy task failed: %v", err)
	}
	if _, err := legacy.Exec(`INSERT INTO settings (key, value) VALUES ('downloadDir', ?), ('jwtSecret', 'legacy-secret')`, downloadDir); err != nil {
		t.Fatalf("insert legacy settings failed: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy DB failed: %v", err)
	}

	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("migrating legacy DB failed: %v", err)
	}
	defer db.Close()

	user, err := db.GetUserByID("user-alice")
	if err != nil {
		t.Fatalf("GetUserByID after migration failed: %v", err)
	}
	if user.TokenVersion != 0 {
		t.Fatalf("expected token_version=0 for legacy user, got %d", user.TokenVersion)
	}
	if found, err := db.GetUserByUsername("ALICE"); err != nil || found == nil || found.ID != user.ID {
		t.Fatalf("case-insensitive lookup failed after migration: found=%v err=%v", found, err)
	}

	task, err := db.GetTaskByID("task-legacy")
	if err != nil {
		t.Fatalf("GetTaskByID after migration failed: %v", err)
	}
	if task.RelativePath != "alice/Show/Show - EP01.mp4" {
		t.Fatalf("unexpected backfilled relative path: %q", task.RelativePath)
	}
	owned, err := db.IsTaskFileOwnedByUser(task.RelativePath, "user-alice")
	if err != nil || !owned {
		t.Fatalf("legacy task ownership check failed: owned=%v err=%v", owned, err)
	}

	settings, _ := db.GetSettings()
	if settings.JWTSecret != "legacy-secret" {
		t.Fatalf("legacy JWT secret was not preserved: %q", settings.JWTSecret)
	}
	if settings.DownloadDir != downloadDir {
		t.Fatalf("legacy download dir was not preserved: %q", settings.DownloadDir)
	}
}
