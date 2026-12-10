package downloader

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"ziyuan-backend/internal/model"
)

// runDirectFileTask downloads standalone files (.mp4 / .mkv / .webm) with resume support
func (m *Manager) runDirectFileTask(ctx context.Context, at *activeTask) {
	task := at.task
	defer func() {
		defer func() {
			if at != nil && at.done != nil {
				select {
				case <-at.done:
				default:
					close(at.done)
				}
			}
		}()

		m.mu.Lock()
		delete(m.activeTasks, task.ID)
		_, isDeleted := m.deletedTasks[task.ID]
		m.mu.Unlock()

		if isDeleted {
			m.TriggerSchedule()
			return
		}

		// Snapshot the task under the lock: the speed ticker and Pause/Retry handlers
		// read and mutate these fields concurrently, so every access must hold at.mu.
		at.mu.Lock()
		snapshot := *task
		at.mu.Unlock()
		if snapshot.Status != model.StatusDownloading {
			snapshot.SpeedBytesSec = 0
		}

		// Guard: If task was cancelled and deleted from database, do not re-insert or broadcast
		existing, _ := m.db.GetTaskByID(snapshot.ID)
		if existing == nil {
			m.TriggerSchedule()
			return
		}
		if existing.Status == model.StatusPending && (snapshot.Status == model.StatusPaused || snapshot.Status == model.StatusFailed) {
			m.TriggerSchedule()
			return
		}

		m.saveTask(&snapshot)

		m.broadcast(model.DownloadEvent{
			TaskID:             snapshot.ID,
			UserID:             snapshot.UserID,
			Title:              snapshot.Title,
			Episode:            snapshot.Episode,
			Status:             snapshot.Status,
			Progress:           snapshot.Progress,
			DownloadedSegments: snapshot.DownloadedSegments,
			TotalSegments:      snapshot.TotalSegments,
			TotalBytes:         snapshot.TotalBytes,
			ErrorMsg:           snapshot.ErrorMsg,
		})

		m.TriggerSchedule()
	}()

	settings, err := m.db.GetSettings()
	if err != nil {
		settings = model.Settings{MaxThreadsPerTask: 8}
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = err.Error()
		at.mu.Unlock()
		return
	}

	at.mu.Lock()
	task.TotalSegments = 1
	at.mu.Unlock()
	pool := NewWorkerPool(settings.MaxThreadsPerTask, m.speedLimiter)

	err = pool.DownloadDirectFile(ctx, task.SourceURL, task.FilePath, func(downloadedBytes int64, totalBytes int64, newBytes int64) {
		at.mu.Lock()
		task.TotalBytes = totalBytes
		if totalBytes > 0 {
			task.Progress = float64(downloadedBytes) / float64(totalBytes) * 100.0
		}
		if downloadedBytes >= totalBytes && totalBytes > 0 {
			task.DownloadedSegments = 1
		}
		at.mu.Unlock()

		if newBytes > 0 {
			atomic.AddInt64(&at.recentBytes, newBytes)
		}
	})

	if err != nil {
		if ctx.Err() == context.Canceled {
			at.mu.Lock()
			task.Status = model.StatusPaused
			at.mu.Unlock()
			return
		}

		m.mu.Lock()
		retryCount := m.autoRetryCounts[task.ID]
		if isTransientNetworkError(err) && retryCount < 3 {
			m.autoRetryCounts[task.ID] = retryCount + 1
			m.retryWaitUntil[task.ID] = time.Now().Add(12 * time.Second)
			m.mu.Unlock()

			at.mu.Lock()
			task.Status = model.StatusPending
			task.ErrorMsg = fmt.Sprintf("直接下载暂时中断，将在 12 秒后断点续传重试 (%d/3): %v", retryCount+1, err)
			at.mu.Unlock()
			slog.Warn("transient error for direct file task; auto-retry in 12s", "task_id", task.ID, "attempt", retryCount+1)
			time.AfterFunc(12*time.Second, func() { m.TriggerSchedule() })
			return
		}
		delete(m.autoRetryCounts, task.ID)
		delete(m.retryWaitUntil, task.ID)
		m.mu.Unlock()

		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = err.Error()
		at.mu.Unlock()
		return
	}

	at.mu.Lock()
	task.Status = model.StatusCompleted
	task.Progress = 100.0
	task.DownloadedSegments = 1
	task.SpeedBytesSec = 0
	if fi, err := os.Stat(task.FilePath); err == nil && fi.Size() > 0 {
		task.TotalBytes = fi.Size()
	}
	absBase, _ := filepath.Abs(settings.DownloadDir)
	if rel, err := filepath.Rel(absBase, task.FilePath); err == nil && !strings.HasPrefix(rel, "..") {
		task.RelativePath = filepath.ToSlash(rel)
	}
	completedSnapshot := *task
	at.mu.Unlock()

	m.mu.Lock()
	delete(m.autoRetryCounts, completedSnapshot.ID)
	delete(m.retryWaitUntil, completedSnapshot.ID)
	m.mu.Unlock()
	slog.Info("direct file download completed", "file", completedSnapshot.FilePath, "bytes", completedSnapshot.TotalBytes)

	// Persist completed status immediately to database before triggering auto-merge
	// so concurrent ClaimAutoMergeBatch sees all completed episodes without race condition
	m.saveTask(&completedSnapshot)

	if completedSnapshot.AutoMergeBatchID != "" {
		go m.checkAndTriggerAutoMerge(completedSnapshot.AutoMergeBatchID, completedSnapshot.UserID, completedSnapshot.Username, completedSnapshot.Title)
	}
}

// checkAndTriggerAutoMerge verifies if all tasks of a batch are completed and automatically triggers episode merging on the server
