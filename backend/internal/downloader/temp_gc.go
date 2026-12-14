package downloader

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

// CheckDiskSpaceGuard checks if available disk space meets the safety threshold
func (m *Manager) CheckDiskSpaceGuard() error {
	settings, err := m.db.GetSettings()
	if err != nil {
		return nil
	}

	info, err := GetDiskSpace(settings.DownloadDir)
	if err != nil {
		return nil
	}

	minGB := settings.MinFreeDiskGB
	if minGB <= 0 {
		minGB = 1
	}
	minRequired := uint64(minGB) * 1024 * 1024 * 1024

	if info.AvailableBytes < minRequired {
		return fmt.Errorf("磁盘可用空间不足（当前剩余 %s，低于安全防护阈值 %d GB），已阻止创建或合并任务以防系统磁盘写满", info.AvailableFormat, minGB)
	}
	return nil
}

type TempStats struct {
	TotalBytes      int64  `json:"totalBytes"`
	TotalFormat     string `json:"totalFormat"`
	TotalFolders    int    `json:"totalFolders"`
	OrphanedFolders int    `json:"orphanedFolders"`
	OrphanedBytes   int64  `json:"orphanedBytes"`
	OrphanedFormat  string `json:"orphanedFormat"`
}

// GetTempStats calculates total and orphaned disk usage inside .temp
func (m *Manager) GetTempStats() (*TempStats, error) {
	settings, err := m.db.GetSettings()
	if err != nil {
		return nil, err
	}

	tempBase := filepath.Join(settings.DownloadDir, ".temp")
	entries, err := os.ReadDir(tempBase)
	if err != nil {
		if os.IsNotExist(err) {
			return &TempStats{TotalFormat: "0 B", OrphanedFormat: "0 B"}, nil
		}
		return nil, err
	}

	stats := &TempStats{}
	m.mu.RLock()
	activeMap := make(map[string]bool)
	activeTempDirs := make(map[string]bool)
	hasMergingTask := false
	for id, at := range m.activeTasks {
		activeMap[id] = true
		// Workers write at.task.Status under at.mu (start/merge/finish), so take the same
		// lock for this snapshot instead of racing with those writes. Lock order stays
		// m.mu -> at.mu, matching speedTicker/PauseTask/Shutdown.
		at.mu.Lock()
		if at.task != nil {
			if at.task.Status == model.StatusMerging {
				hasMergingTask = true
			}
			if at.task.TempDir != "" {
				activeTempDirs[filepath.Base(at.task.TempDir)] = true
			}
		}
		at.mu.Unlock()
	}
	m.mu.RUnlock()

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		stats.TotalFolders++
		folderPath := filepath.Join(tempBase, entry.Name())
		var folderSize int64
		_ = filepath.Walk(folderPath, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && fi != nil && !fi.IsDir() {
				folderSize += fi.Size()
			}
			return nil
		})
		stats.TotalBytes += folderSize

		// Determine if orphaned (protecting active tasks and active merge jobs)
		isOrphan := false
		if !activeMap[entry.Name()] && !activeTempDirs[entry.Name()] {
			if strings.HasPrefix(entry.Name(), "merge_") {
				if !hasMergingTask {
					if fi, err := os.Stat(folderPath); err == nil && time.Since(fi.ModTime()) > 2*time.Hour {
						isOrphan = true
					}
				}
			} else {
				t, err := m.db.GetTaskByID(entry.Name())
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				if t == nil || t.Status == model.StatusCompleted {
					isOrphan = true
				}
			}
		}
		if isOrphan {
			stats.OrphanedFolders++
			stats.OrphanedBytes += folderSize
		}
	}

	stats.TotalFormat = formatDiskBytes(uint64(stats.TotalBytes))
	stats.OrphanedFormat = formatDiskBytes(uint64(stats.OrphanedBytes))
	return stats, nil
}

// CleanTempDirs removes orphaned or non-active temporary segment folders
func (m *Manager) CleanTempDirs(cleanAllNonActive bool) (int, int64, string, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	settings, err := m.db.GetSettings()
	if err != nil {
		return 0, 0, "0 B", err
	}

	tempBase := filepath.Join(settings.DownloadDir, ".temp")
	entries, err := os.ReadDir(tempBase)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, "0 B", nil
		}
		return 0, 0, "0 B", err
	}

	m.mu.RLock()
	activeMap := make(map[string]bool)
	activeTempDirs := make(map[string]bool)
	hasMergingTask := false
	for id, at := range m.activeTasks {
		activeMap[id] = true
		// Workers write at.task.Status under at.mu (start/merge/finish), so take the same
		// lock for this snapshot instead of racing with those writes. Lock order stays
		// m.mu -> at.mu, matching speedTicker/PauseTask/Shutdown.
		at.mu.Lock()
		if at.task != nil {
			if at.task.Status == model.StatusMerging {
				hasMergingTask = true
			}
			if at.task.TempDir != "" {
				activeTempDirs[filepath.Base(at.task.TempDir)] = true
			}
		}
		at.mu.Unlock()
	}
	m.mu.RUnlock()

	cleanedCount := 0
	var freedBytes int64

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		folderName := entry.Name()
		if activeMap[folderName] || activeTempDirs[folderName] {
			continue
		}

		// Protect actively running merge temporary folders from accidental cleanup
		if strings.HasPrefix(folderName, "merge_") && (hasMergingTask || activeTempDirs[folderName]) {
			continue
		}

		shouldDelete := cleanAllNonActive
		if !shouldDelete {
			if strings.HasPrefix(folderName, "merge_") {
				folderPath := filepath.Join(tempBase, folderName)
				if fi, err := os.Stat(folderPath); err == nil && time.Since(fi.ModTime()) > 2*time.Hour {
					shouldDelete = true
				}
			} else {
				t, err := m.db.GetTaskByID(folderName)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return cleanedCount, freedBytes, formatDiskBytes(uint64(freedBytes)), err
				}
				if t == nil || t.Status == model.StatusCompleted {
					shouldDelete = true
				}
			}
		}

		if shouldDelete {
			folderPath := filepath.Join(tempBase, folderName)
			var size int64
			_ = filepath.Walk(folderPath, func(_ string, fi os.FileInfo, err error) error {
				if err == nil && fi != nil && !fi.IsDir() {
					size += fi.Size()
				}
				return nil
			})
			if err := os.RemoveAll(folderPath); err == nil {
				cleanedCount++
				freedBytes += size
			}
		}
	}

	freedFormat := formatDiskBytes(uint64(freedBytes))
	slog.Info("cleaned temporary folders", "folders", cleanedCount, "freed", freedFormat)
	return cleanedCount, freedBytes, freedFormat, nil
}

// startOrphanTempCleaner runs in background to periodically prune abandoned .temp directories
func (m *Manager) startOrphanTempCleaner() {
	// Initial delayed check 1 minute after server boot to avoid competing with startup I/O
	select {
	case <-m.stopCh:
		return
	case <-time.After(1 * time.Minute):
	}
	m.runSafeTempOrphanGC()

	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.runSafeTempOrphanGC()
		}
	}
}

func (m *Manager) runSafeTempOrphanGC() {
	count, _, freedStr, err := m.CleanTempDirs(false)
	if err != nil {
		slog.Error("periodic orphan cleaner encountered error", "error", err)
	} else if count > 0 {
		slog.Info("periodic scan completed", "purged", count, "freed", freedStr)
	}
}
