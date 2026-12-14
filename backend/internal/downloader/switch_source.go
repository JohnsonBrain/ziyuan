package downloader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

// preserving the task ID, file paths, and crucially the AutoMergeBatchID so full-series auto merge
// does not lose this episode.
func (m *Manager) SwitchTaskSource(taskID string, newSourceName string, newSourceURL string) (*model.DownloadTask, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	newSourceName = strings.TrimSpace(newSourceName)
	newSourceURL = strings.TrimSpace(newSourceURL)
	if newSourceName == "" || newSourceURL == "" {
		return nil, fmt.Errorf("采集源名称与播放地址不能为空")
	}

	task, err := m.db.GetTaskByID(taskID)
	if err != nil || task == nil {
		return nil, fmt.Errorf("找不到下载任务: %s", taskID)
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return nil, fmt.Errorf("全集合并任务不支持换源重试")
	}

	// Stop the old writer before changing its source or cleaning up its files.
	if err := m.stopTaskWorker(taskID); err != nil {
		return nil, err
	}
	task, err = m.db.GetTaskByID(taskID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()

	// 2. Clean up temporary directory and partial file from previous source to prevent segment mixing
	if task.TempDir != "" {
		if err := os.RemoveAll(task.TempDir); err != nil {
			return nil, err
		}
	}
	settings, _ := m.db.GetSettings()
	if settings.DownloadDir != "" {
		standardTemp := filepath.Join(settings.DownloadDir, ".temp", taskID)
		if err := os.RemoveAll(standardTemp); err != nil {
			return nil, err
		}
	}
	if task.FilePath != "" {
		if err := os.Remove(task.FilePath + ".part"); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}

	// 3. Update task metadata in-place while keeping taskID and AutoMergeBatchID intact
	task.SourceName = newSourceName
	task.SourceURL = newSourceURL

	newExt := detectVideoExtension(newSourceURL)
	if task.FilePath != "" {
		oldExt := filepath.Ext(task.FilePath)
		if oldExt != "" && !strings.EqualFold(oldExt, newExt) {
			task.FilePath = strings.TrimSuffix(task.FilePath, oldExt) + newExt
		}
	}
	if task.RelativePath != "" {
		oldExt := filepath.Ext(task.RelativePath)
		if oldExt != "" && !strings.EqualFold(oldExt, newExt) {
			task.RelativePath = strings.TrimSuffix(task.RelativePath, oldExt) + newExt
		}
	}
	task.Status = model.StatusPending
	task.Progress = 0.0
	task.DownloadedSegments = 0
	task.TotalSegments = 0
	task.TotalBytes = 0
	task.SpeedBytesSec = 0
	task.ErrorMsg = ""
	task.UpdatedAt = time.Now()

	if err := m.db.SaveTask(task); err != nil {
		return nil, fmt.Errorf("更新任务信息失败: %w", err)
	}

	// 4. Broadcast reset event
	m.broadcast(model.DownloadEvent{
		TaskID:             task.ID,
		UserID:             task.UserID,
		Title:              task.Title,
		Episode:            task.Episode,
		Status:             model.StatusPending,
		Progress:           0.0,
		SpeedBytesSec:      0,
		DownloadedSegments: 0,
		TotalSegments:      0,
		TotalBytes:         0,
		ErrorMsg:           "",
	})

	m.TriggerSchedule()
	return task, nil
}

// DeleteTask cancels and deletes a task, and thoroughly cleans up all temporary segments
