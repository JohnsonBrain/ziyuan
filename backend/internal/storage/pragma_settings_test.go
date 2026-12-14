package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// TestSQLitePragmasAppliedToAllPooledConnections guards against the previous bug where
// PRAGMAs were executed once with db.Exec and only affected one pooled connection.
// Connection-level settings such as busy_timeout/synchronous must be present on every
// connection, otherwise concurrent writes can fail immediately with SQLITE_BUSY.
func TestSQLitePragmasAppliedToAllPooledConnections(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "pragma.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	for i := 0; i < 3; i++ {
		conn, err := db.db.Conn(ctx)
		if err != nil {
			t.Fatalf("acquire connection %d failed: %v", i, err)
		}
		conns = append(conns, conn)

		var busyTimeout int
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout;").Scan(&busyTimeout); err != nil {
			t.Fatalf("read busy_timeout on connection %d: %v", i, err)
		}
		if busyTimeout != 5000 {
			t.Fatalf("connection %d has busy_timeout=%d, want 5000", i, busyTimeout)
		}

		var syncMode int
		if err := conn.QueryRowContext(ctx, "PRAGMA synchronous;").Scan(&syncMode); err != nil {
			t.Fatalf("read synchronous on connection %d: %v", i, err)
		}
		if syncMode != 1 { // NORMAL
			t.Fatalf("connection %d has synchronous=%d, want NORMAL(1)", i, syncMode)
		}

		var journalMode string
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&journalMode); err != nil {
			t.Fatalf("read journal_mode on connection %d: %v", i, err)
		}
		if !strings.EqualFold(journalMode, "wal") {
			t.Fatalf("connection %d has journal_mode=%q, want wal", i, journalMode)
		}
	}
}

// TestSettingsReadFailureIsNotCached verifies that a transient DB read error does not pin
// the fallback settings (or the fallback JWT secret) for the rest of the process.
func TestSettingsReadFailureIsNotCached(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "settings_fallback.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	realSettings, err := db.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings failed: %v", err)
	}
	if realSettings.JWTSecret == "" {
		t.Fatalf("expected a real JWT secret from the database")
	}

	// Force the next settings read to fail and clear any warm cache.
	db.settingsMu.Lock()
	db.cachedSettings = nil
	db.settingsMu.Unlock()
	if err := db.db.Close(); err != nil {
		t.Fatalf("close underlying DB failed: %v", err)
	}

	fallback, err := db.GetSettings()
	if err == nil {
		t.Fatal("settings read failure was reported as success")
	}
	if fallback.JWTSecret == "" {
		t.Fatalf("expected a per-process fallback JWT secret on read failure")
	}
	if fallback.JWTSecret == "zy-secret-key-2026-safe-default" {
		t.Fatalf("settings read failure must not fall back to the hardcoded JWT secret")
	}
	if fallback.JWTSecret == realSettings.JWTSecret {
		t.Fatalf("settings read failure unexpectedly reused the real JWT secret")
	}

	db.settingsMu.RLock()
	cached := db.cachedSettings
	db.settingsMu.RUnlock()
	if cached != nil {
		t.Fatalf("settings read failure must not populate the settings cache")
	}
}
