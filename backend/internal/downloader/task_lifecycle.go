package downloader

import (
	"fmt"

	"ziyuan-backend/internal/model"
)

// PauseTask pauses a running task
func (m *Manager) PauseTask(taskID string) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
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
			if err := m.db.SaveTask(task); err != nil {
				return err
			}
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

func (m *Manager) stopForRestart(taskID string) (*model.DownloadTask, error) {
	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		return nil, err
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return nil, fmt.Errorf("全集合并任务不能作为网络下载重试，请在已完成分集中重新发起合并")
	}

	if err := m.stopTaskWorker(taskID); err != nil {
		return nil, err
	}
	task, err = m.db.GetTaskByID(taskID)
	if err != nil {
		return nil, err
	}
	if task.Status == model.StatusCompleted {
		return nil, fmt.Errorf("任务已完成，如需重新下载请新建任务")
	}
	m.mu.Lock()
	// Reset auto-retry counter and backoff timer so manual retries receive fresh tolerance
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()
	return task, nil
}

func (m *Manager) RetryTask(taskID string) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	task, err := m.stopForRestart(taskID)
	if err != nil {
		return err
	}

	task.Status = model.StatusPending
	task.ErrorMsg = ""
	task.SpeedBytesSec = 0
	if err := m.db.SaveTask(task); err != nil {
		return err
	}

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
	return m.RetryTask(taskID)
}

func (m *Manager) DeleteTask(taskID string, deleteFile bool) error {
	_, err := m.DeleteTasks([]string{taskID}, deleteFile)
	return err
}

// TopTask boosts task priority to highest, reactivates paused/failed tasks to pending, and immediately wakes scheduler
func (m *Manager) TopTask(taskID string) error {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	maxPri, err := m.db.GetMaxTaskPriority()
	if err != nil {
		return err
	}
	if err := m.db.SetTaskPriority(taskID, maxPri+10); err != nil {
		return err
	}

	// Reset cooldown timer and retry count so user top takes effect immediately
	m.mu.Lock()
	delete(m.retryWaitUntil, taskID)
	delete(m.autoRetryCounts, taskID)
	m.mu.Unlock()

	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		return err
	}
	if task.Status == model.StatusPaused || task.Status == model.StatusFailed {
		if task.SourceName != "本地合并" && task.SourceURL != "" {
			task.Status = model.StatusPending
			task.ErrorMsg = ""
			task.SpeedBytesSec = 0
			if err := m.db.SaveTaskState(task); err != nil {
				return err
			}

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
	} else if task.Status == model.StatusPending {
		m.TriggerSchedule()
	}
	return nil
}
