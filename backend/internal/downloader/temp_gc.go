package downloader

import (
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
	if err != nil || settings.MinFreeDiskGB == 0 {
		return nil
	}

	info, err := GetDiskSpace(settings.DownloadDir)
	if err != nil {
		return nil
	}

	minGB := settings.MinFreeDiskGB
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

type tempFolder struct {
	path   string
	active bool
	orphan bool
}

// Snapshot references before walking potentially large folders. CleanTempDirs
// holds controlMu through deletion so inactive tasks cannot start mid-cleanup.
func (m *Manager) tempFolders(includeInactive bool) ([]tempFolder, error) {
	settings, err := m.db.GetSettings()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(settings.DownloadDir, ".temp")
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	var referenced map[string]bool
	if !includeInactive {
		referenced, err = m.db.UnfinishedTempFolders()
		if err != nil {
			return nil, err
		}
	}
	active := make(map[string]bool)
	merging := false
	m.mu.RLock()
	for id, at := range m.activeTasks {
		active[id] = true
		at.mu.Lock()
		if t := at.task; t != nil {
			if t.TempDir != "" {
				active[filepath.Base(t.TempDir)] = true
			}
			if t.Status == model.StatusMerging {
				merging = true
			}
		}
		at.mu.Unlock()
	}
	m.mu.RUnlock()

	var folders []tempFolder
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		mergeDir := strings.HasPrefix(name, "merge_")
		folder := tempFolder{path: filepath.Join(base, name), active: active[name] || (mergeDir && merging)}
		if !includeInactive && !folder.active && !referenced[name] {
			folder.orphan = true
			if mergeDir {
				info, err := entry.Info()
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return nil, err
				}
				folder.orphan = time.Since(info.ModTime()) > 2*time.Hour
			}
		}
		folders = append(folders, folder)
	}
	return folders, nil
}

func tempFolderSize(path string) (int64, error) {
	var size int64
	err := filepath.Walk(path, func(_ string, fi os.FileInfo, err error) error {
		// A worker may have removed the file since the directory listing.
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			size += fi.Size()
		}
		return nil
	})
	return size, err
}

func (m *Manager) GetTempStats() (*TempStats, error) {
	folders, err := m.tempFolders(false)
	if err != nil {
		return nil, err
	}
	stats := &TempStats{TotalFolders: len(folders)}
	for _, folder := range folders {
		size, err := tempFolderSize(folder.path)
		if err != nil {
			return nil, err
		}
		stats.TotalBytes += size
		if folder.orphan {
			stats.OrphanedFolders++
			stats.OrphanedBytes += size
		}
	}
	stats.TotalFormat = formatDiskBytes(uint64(stats.TotalBytes))
	stats.OrphanedFormat = formatDiskBytes(uint64(stats.OrphanedBytes))
	return stats, nil
}

// CleanTempDirs removes orphaned or explicitly selected non-active folders.
func (m *Manager) CleanTempDirs(cleanAllNonActive bool) (int, int64, string, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	folders, err := m.tempFolders(cleanAllNonActive)
	if err != nil {
		return 0, 0, "0 B", err
	}
	cleaned := 0
	var freed int64
	var failures []error
	for _, folder := range folders {
		if folder.active || (!cleanAllNonActive && !folder.orphan) {
			continue
		}
		size, err := tempFolderSize(folder.path)
		if err == nil {
			err = os.RemoveAll(folder.path)
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		cleaned++
		freed += size
	}
	formatted := formatDiskBytes(uint64(freed))
	slog.Info("cleaned temporary folders", "folders", cleaned, "freed", formatted)
	return cleaned, freed, formatted, errors.Join(failures...)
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
