package downloader

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

// BatchPause pauses multiple tasks
func (m *Manager) BatchPause(taskIDs []string) int {
	count := 0
	for _, id := range taskIDs {
		if err := m.PauseTask(id); err == nil {
			count++
		}
	}
	return count
}

// BatchResume resumes multiple tasks
func (m *Manager) BatchResume(taskIDs []string) int {
	count := 0
	for _, id := range taskIDs {
		if err := m.ResumeTask(id); err == nil {
			count++
		}
	}
	return count
}

// BatchDelete cancels and deletes multiple tasks in a single database transaction with aggregated file cleanup
func (m *Manager) BatchDelete(taskIDs []string, deleteFile bool) int {
	if len(taskIDs) == 0 {
		return 0
	}

	// 1. Cancel active running tasks and clear retries under manager lock
	m.mu.Lock()
	cancelled := make([]*activeTask, 0, len(taskIDs))
	for _, id := range taskIDs {
		m.deletedTasks[id] = struct{}{}
		if at, running := m.activeTasks[id]; running {
			at.cancel()
			delete(m.activeTasks, id)
			cancelled = append(cancelled, at)
		}
		delete(m.autoRetryCounts, id)
		delete(m.retryWaitUntil, id)
	}
	m.mu.Unlock()

	// 1b. Wait for cancelled workers to unwind before touching the filesystem.
	// Background workers (segment pool / ffmpeg merge) may still hold handles on the
	// temp dir and output file, which makes os.Remove fail on Windows and lets a
	// finishing worker recreate .part files right after the cleanup below.
	for _, at := range cancelled {
		if at == nil || at.done == nil {
			continue
		}
		select {
		case <-at.done:
		case <-time.After(2 * time.Second):
			slog.Warn("BatchDelete: worker still running after 2s, continuing with cleanup")
		}
	}

	defer func() {
		m.mu.Lock()
		for _, id := range taskIDs {
			delete(m.deletedTasks, id)
		}
		m.mu.Unlock()
	}()

	// 2. Collect tasks, clean up temp directories and media files
	settings, _ := m.db.GetSettings()
	parentDirs := make(map[string]struct{})
	for _, id := range taskIDs {
		task, err := m.db.GetTaskByID(id)
		if err != nil || task == nil {
			continue
		}

		if task.AutoMergeBatchID != "" {
			m.mu.Lock()
			delete(m.autoMergeRetries, task.AutoMergeBatchID)
			m.mu.Unlock()
		}

		if task.TempDir != "" {
			_ = os.RemoveAll(task.TempDir)
		}
		if settings.DownloadDir != "" {
			standardTemp := filepath.Join(settings.DownloadDir, ".temp", id)
			_ = os.RemoveAll(standardTemp)
		}

		if deleteFile {
			targetPath := task.FilePath
			if targetPath == "" && task.RelativePath != "" && settings.DownloadDir != "" {
				targetPath = filepath.Join(settings.DownloadDir, task.RelativePath)
			} else if targetPath != "" && !filepath.IsAbs(targetPath) && settings.DownloadDir != "" {
				targetPath = filepath.Join(settings.DownloadDir, targetPath)
			}
			if targetPath != "" {
				_ = os.Remove(targetPath)
				_ = os.Remove(targetPath + ".part")
				baseWithoutExt := strings.TrimSuffix(targetPath, filepath.Ext(targetPath))
				for _, ext := range []string{".ts", ".mp4", ".mkv", ".webm", ".mov", ".flv", ".avi", ".m4v"} {
					_ = os.Remove(baseWithoutExt + ext)
					_ = os.Remove(baseWithoutExt + ext + ".part")
				}

				parentDir := filepath.Dir(targetPath)
				if parentDir != "" {
					parentDirs[parentDir] = struct{}{}
				}
			}
		}
	}

	// 3. Prune empty parent series directories and user folders
	if deleteFile && len(parentDirs) > 0 {
		downloadDirAbs, _ := filepath.Abs(settings.DownloadDir)

		for pDir := range parentDirs {
			if entries, err := os.ReadDir(pDir); err == nil && len(entries) == 0 {
				_ = os.Remove(pDir)

				userDir := filepath.Dir(pDir)
				userDirAbs, _ := filepath.Abs(userDir)
				if userDirAbs != "" && userDirAbs != downloadDirAbs {
					if uEntries, err := os.ReadDir(userDir); err == nil && len(uEntries) == 0 {
						_ = os.Remove(userDir)
					}
				}
			}
		}
	}

	// 4. Batch delete records from database in a single atomic transaction
	affected, err := m.db.BatchDeleteTasks(taskIDs)
	if err != nil {
		slog.Error("BatchDeleteTasks error", "error", err)
	}

	// 5. Wake scheduler once
	m.TriggerSchedule()

	return int(affected)
}

// CleanupUserTasks cancels all running tasks of a user and removes them from memory & scheduler
func (m *Manager) CleanupUserTasks(userID string, deleteFiles bool) error {
	tasks, err := m.db.GetTasksByUser(userID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := m.DeleteTask(t.ID, deleteFiles); err != nil {
			slog.Warn("failed to delete user task during cleanup", "task_id", t.ID, "error", err)
		}
	}
	return nil
}

// Shutdown pauses all tasks cleanly
func (m *Manager) Shutdown() {
	m.stopOnce.Do(func() { close(m.stopCh) })

	m.mu.Lock()
	m.closing = true
	if m.retryTimer != nil {
		m.retryTimer.Stop()
		m.retryTimer = nil
	}
	var tasksToSave []*model.DownloadTask
	for _, at := range m.activeTasks {
		at.mu.Lock()
		if at.task != nil && (at.task.SourceName == "本地合并" || at.task.SourceURL == "" || at.task.Status == model.StatusMerging) {
			at.task.Status = model.StatusFailed
			at.task.ErrorMsg = "服务关闭导致合并中断，请重新发起合并"
			at.task.SpeedBytesSec = 0
		} else if at.task != nil {
			at.task.Status = model.StatusPaused
		}
		at.mu.Unlock()
		at.cancel()
		tasksToSave = append(tasksToSave, at.task)
	}
	m.mu.Unlock()

	// Wait for task/merge goroutines to finish before the caller closes the database.
	jobsDone := make(chan struct{})
	go func() {
		m.jobWG.Wait()
		close(jobsDone)
	}()
	select {
	case <-jobsDone:
	case <-time.After(15 * time.Second):
		slog.Warn("shutdown timed out waiting for active tasks to stop", "active", len(tasksToSave))
	}

	// Stop the ticker/scheduler/temp-cleaner before the DB is closed.
	bgDone := make(chan struct{})
	go func() {
		m.bgWG.Wait()
		close(bgDone)
	}()
	select {
	case <-bgDone:
	case <-time.After(5 * time.Second):
		slog.Warn("shutdown timed out waiting for background workers")
	}

	for _, t := range tasksToSave {
		m.saveTask(t)
	}
}
