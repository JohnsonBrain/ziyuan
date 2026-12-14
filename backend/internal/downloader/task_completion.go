package downloader

import (
	"fmt"
	"log/slog"
	"time"

	"ziyuan-backend/internal/model"
)

// finishDownloadTask keeps the worker registered until its final database write
// finishes. A retry or source switch can then wait on done without racing a late
// save or letting an old worker unregister its replacement.
func (m *Manager) finishDownloadTask(at *activeTask) {
	id := at.task.ID
	defer func() {
		m.mu.Lock()
		if m.activeTasks[id] == at {
			delete(m.activeTasks, id)
		}
		m.mu.Unlock()
		if at.done != nil {
			close(at.done)
		}
		m.TriggerSchedule()
	}()

	m.mu.RLock()
	_, deleted := m.deletedTasks[id]
	m.mu.RUnlock()
	if deleted {
		return
	}
	at.mu.Lock()
	snapshot := *at.task
	at.mu.Unlock()
	if snapshot.Status != model.StatusDownloading {
		snapshot.SpeedBytesSec = 0
	}
	existing, err := m.db.GetTaskByID(id)
	if err != nil || existing == nil {
		return
	}
	if existing.Status == model.StatusPending && (snapshot.Status == model.StatusPaused || snapshot.Status == model.StatusFailed) {
		return
	}
	if err := m.db.SaveTaskState(&snapshot); err != nil {
		slog.Error("failed to finalize download", "task_id", id, "error", err)
		return
	}
	m.broadcast(model.DownloadEvent{
		TaskID: snapshot.ID, UserID: snapshot.UserID, Title: snapshot.Title, Episode: snapshot.Episode,
		Status: snapshot.Status, Progress: snapshot.Progress, DownloadedSegments: snapshot.DownloadedSegments,
		TotalSegments: snapshot.TotalSegments, TotalBytes: snapshot.TotalBytes, ErrorMsg: snapshot.ErrorMsg,
	})
	if snapshot.Status == model.StatusCompleted {
		// A concurrent batch request can assign this episode after the worker
		// captured its snapshot. Consult the persisted assignment after saving.
		completed, err := m.db.GetTaskByID(id)
		if err == nil && completed.AutoMergeBatchID != "" {
			m.scheduleAutoMerge(completed.AutoMergeBatchID, completed.UserID, completed.Username, completed.Title)
		}
	}
}

// stopTaskWorker must be called while controlMu is held, without holding mu.
// On timeout the worker stays registered and the caller must leave its files and
// metadata intact, so a second writer can never reuse them while it unwinds.
func (m *Manager) stopTaskWorker(taskID string) error {
	m.mu.Lock()
	at := m.activeTasks[taskID]
	if at != nil {
		at.cancel()
		if at.done == nil {
			delete(m.activeTasks, taskID)
		}
	}
	m.mu.Unlock()
	if at == nil || at.done == nil {
		return nil
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-at.done:
		return nil
	case <-timer.C:
		return fmt.Errorf("任务仍在停止，请稍后重试")
	}
}
