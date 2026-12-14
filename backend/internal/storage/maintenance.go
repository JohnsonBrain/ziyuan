package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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

	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(100*(1<<attempt)) * time.Millisecond)
		}
		// VACUUM INTO accepts an empty file. Publish the snapshot only after SQLite
		// has finished so an interrupted backup preserves the previous snapshot.
		tmp, err := os.CreateTemp(filepath.Dir(destPath), ".snapshot-*")
		if err != nil {
			return err
		}
		if err = tmp.Close(); err == nil {
			_, err = s.db.Exec("VACUUM INTO ?", tmp.Name())
		}
		if err == nil {
			err = os.Rename(tmp.Name(), destPath)
		}
		if err == nil {
			return nil
		}
		_ = os.Remove(tmp.Name())
		lowerMsg := strings.ToLower(err.Error())
		if attempt == 2 || (!strings.Contains(lowerMsg, "locked") && !strings.Contains(lowerMsg, "busy")) {
			return fmt.Errorf("create SQLite snapshot: %w", err)
		}
	}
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
