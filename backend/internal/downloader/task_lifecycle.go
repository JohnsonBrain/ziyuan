package downloader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

// PauseTask pauses a running task
func (m *Manager) PauseTask(taskID string) error {
	m.mu.Lock()
	delete(m.retryWaitUntil, taskID)
	at, running := m.activeTasks[taskID]
	if !running {
		m.mu.Unlock()
		task, err := m.db.GetTaskByID(taskID)
		if err != nil {
			return err
		}
		if task.SourceName == "本地合并" || task.SourceURL == "" {
			return fmt.Errorf("全集合并任务不支持暂停，如需停止请直接删除该合并任务")
		}
		switch task.Status {
		case model.StatusPaused:
			// Already paused: idempotent success, nothing to persist or broadcast.
			return nil
		case model.StatusDownloading, model.StatusPending, model.StatusMerging:
			task.Status = model.StatusPaused
			m.saveTask(task)
			m.broadcast(model.DownloadEvent{
				TaskID:             task.ID,
				UserID:             task.UserID,
				Title:              task.Title,
				Episode:            task.Episode,
				Status:             model.StatusPaused,
				Progress:           task.Progress,
				SpeedBytesSec:      0,
				DownloadedSegments: task.DownloadedSegments,
				TotalSegments:      task.TotalSegments,
				TotalBytes:         task.TotalBytes,
				ErrorMsg:           "",
			})
			return nil
		case model.StatusCompleted:
			// Returning nil here made the UI toast "任务已暂停" and inflated BatchPause's
			// count for tasks that were never paused.
			return fmt.Errorf("任务已完成，无法暂停")
		case model.StatusFailed:
			return fmt.Errorf("任务已失败，如需重新下载请使用重试")
		default:
			return fmt.Errorf("任务当前状态为 %s，无法暂停", task.Status)
		}
	}

	at.mu.Lock()
	if at.task != nil && (at.task.SourceName == "本地合并" || at.task.SourceURL == "") {
		at.mu.Unlock()
		m.mu.Unlock()
		return fmt.Errorf("全集合并任务不支持暂停，如需停止请直接删除该合并任务")
	}
	if at.task != nil {
		at.task.Status = model.StatusPaused
	}
	at.mu.Unlock()
	at.cancel()
	m.mu.Unlock()
	return nil
}

// RetryTask resets a failed or paused task to pending and re-queues it for download
func (m *Manager) RetryTask(taskID string) error {
	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		return err
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return fmt.Errorf("全集合并任务不能作为网络下载重试，请在已完成分集中重新发起合并")
	}

	// 1. Cancel and remove active running task if still hanging or active
	m.mu.Lock()
	at, running := m.activeTasks[taskID]
	if running {
		at.cancel()
		delete(m.activeTasks, taskID)
	}
	// Reset auto-retry counter and backoff timer so manual retries receive fresh tolerance
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()

	if running && at != nil && at.done != nil {
		select {
		case <-at.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	task.Status = model.StatusPending
	task.ErrorMsg = ""
	task.SpeedBytesSec = 0
	m.saveTask(task)

	// Broadcast reset event so frontend immediately updates badge/status
	m.broadcast(model.DownloadEvent{
		TaskID:             task.ID,
		UserID:             task.UserID,
		Title:              task.Title,
		Episode:            task.Episode,
		Status:             model.StatusPending,
		Progress:           task.Progress,
		SpeedBytesSec:      0,
		DownloadedSegments: task.DownloadedSegments,
		TotalSegments:      task.TotalSegments,
		TotalBytes:         task.TotalBytes,
		ErrorMsg:           "",
	})

	m.TriggerSchedule()
	return nil
}

// ResumeTask resumes a paused or failed task
func (m *Manager) ResumeTask(taskID string) error {
	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		return err
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return fmt.Errorf("全集合并任务不能作为网络下载恢复，请在已完成分集中重新发起合并")
	}
	return m.RetryTask(taskID)
}

// SwitchTaskSource cleanly switches an existing task to a new source URL and restarts it in-place,
func (m *Manager) DeleteTask(taskID string, deleteFile bool) error {
	m.mu.Lock()
	m.deletedTasks[taskID] = struct{}{}
	at, running := m.activeTasks[taskID]
	if running {
		at.cancel()
		delete(m.activeTasks, taskID)
	}
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()

	if running && at != nil && at.done != nil {
		select {
		case <-at.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	defer func() {
		m.mu.Lock()
		delete(m.deletedTasks, taskID)
		m.mu.Unlock()
	}()

	task, err := m.db.GetTaskByID(taskID)
	if err == nil {
		if task.AutoMergeBatchID != "" {
			m.mu.Lock()
			delete(m.autoMergeRetries, task.AutoMergeBatchID)
			m.mu.Unlock()
		}
		settings, _ := m.db.GetSettings()
		// Clean up temporary segments directory
		if task.TempDir != "" {
			_ = os.RemoveAll(task.TempDir)
		}
		if settings.DownloadDir != "" {
			standardTemp := filepath.Join(settings.DownloadDir, ".temp", taskID)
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

				// Prune empty parent series directory if no other files remain
				parentDir := filepath.Dir(targetPath)
				if entries, err := os.ReadDir(parentDir); err == nil && len(entries) == 0 {
					_ = os.Remove(parentDir)

					// Prune empty user root directory if no other series remain
					userDir := filepath.Dir(parentDir)
					downloadDirAbs, _ := filepath.Abs(settings.DownloadDir)
					userDirAbs, _ := filepath.Abs(userDir)
					if userDirAbs != "" && userDirAbs != downloadDirAbs {
						if uEntries, err := os.ReadDir(userDir); err == nil && len(uEntries) == 0 {
							_ = os.Remove(userDir)
						}
					}
				}
			}
		}
	}

	err = m.db.DeleteTask(taskID)
	m.TriggerSchedule()
	return err
}

// TopTask boosts task priority to highest, reactivates paused/failed tasks to pending, and immediately wakes scheduler
func (m *Manager) TopTask(taskID string) error {
	maxPri, _ := m.db.GetMaxTaskPriority()
	if err := m.db.SetTaskPriority(taskID, maxPri+10); err != nil {
		return err
	}

	// Reset cooldown timer and retry count so user top takes effect immediately
	m.mu.Lock()
	delete(m.retryWaitUntil, taskID)
	delete(m.autoRetryCounts, taskID)
	m.mu.Unlock()

	task, err := m.db.GetTaskByID(taskID)
	if err == nil && (task.Status == model.StatusPaused || task.Status == model.StatusFailed) {
		if task.SourceName != "本地合并" && task.SourceURL != "" {
			task.Status = model.StatusPending
			task.ErrorMsg = ""
			task.SpeedBytesSec = 0
			m.saveTask(task)

			m.broadcast(model.DownloadEvent{
				TaskID:             task.ID,
				UserID:             task.UserID,
				Title:              task.Title,
				Episode:            task.Episode,
				Status:             model.StatusPending,
				Progress:           task.Progress,
				SpeedBytesSec:      0,
				DownloadedSegments: task.DownloadedSegments,
				TotalSegments:      task.TotalSegments,
				TotalBytes:         task.TotalBytes,
				ErrorMsg:           "",
			})
			m.TriggerSchedule()
		}
	} else if err == nil && task.Status == model.StatusPending {
		m.TriggerSchedule()
	}
	return nil
}
