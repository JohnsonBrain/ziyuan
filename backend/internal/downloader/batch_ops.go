package downloader

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/google/uuid"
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

func (m *Manager) DeleteTasks(taskIDs []string, deleteFile bool) (int, error) {
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if len(taskIDs) == 0 {
		return 0, nil
	}
	settings, err := m.db.GetSettings()
	if err != nil {
		return 0, err
	}

	// 1. Cancel active running tasks and clear retries under manager lock
	m.mu.Lock()
	for _, id := range taskIDs {
		if at, running := m.activeTasks[id]; running {
			at.cancel()
		}
		delete(m.autoRetryCounts, id)
		delete(m.retryWaitUntil, id)
	}
	m.mu.Unlock()

	defer m.TriggerSchedule()
	readyIDs := make([]string, 0, len(taskIDs))
	seen := make(map[string]bool, len(taskIDs))
	parentDirs := make(map[string]struct{})
	var planned []storage.StagedDeletion
	var failures []error
	for _, id := range taskIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := m.stopTaskWorker(id); err != nil {
			failures = append(failures, err)
			continue
		}
		task, err := m.db.GetTaskByID(id)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		files, err := planTaskDeletion(task, settings.DownloadDir, deleteFile)
		if err != nil {
			failures = append(failures, fmt.Errorf("清理任务 %s 失败: %w", id, err))
			continue
		}
		planned = append(planned, files...)
		readyIDs = append(readyIDs, id)

		if task.AutoMergeBatchID != "" {
			m.mu.Lock()
			delete(m.autoMergeRetries, autoMergeKey{task.AutoMergeBatchID, task.UserID, task.Title})
			m.mu.Unlock()
		}
	}

	if err := m.db.RecordDeletions(planned); err != nil {
		return 0, errors.Join(errors.Join(failures...), err)
	}
	for _, file := range planned {
		if err := os.Rename(file.Original, stagedPath(file)); err != nil {
			return 0, errors.Join(errors.Join(failures...), err, m.recoverDeletions(planned))
		}
		parentDirs[filepath.Dir(file.Original)] = struct{}{}
	}
	affected, err := m.db.BatchDeleteTasks(readyIDs)
	if len(planned) > 0 {
		err = errors.Join(err, m.recoverDeletions(planned))
	}
	if err != nil {
		return int(affected), errors.Join(errors.Join(failures...), err)
	}

	if deleteFile && len(parentDirs) > 0 {
		downloadDirAbs, _ := filepath.Abs(settings.DownloadDir)

		for pDir := range parentDirs {
			parentAbs, err := filepath.Abs(pDir)
			if err != nil || parentAbs == downloadDirAbs || filepath.Dir(parentAbs) == downloadDirAbs {
				continue
			}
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

	return int(affected), errors.Join(failures...)
}

func stagedPath(file storage.StagedDeletion) string {
	return filepath.Join(filepath.Dir(file.Original), ".deleting-"+file.ID+".part")
}

func (m *Manager) recoverDeletions(batch []storage.StagedDeletion) error {
	files, err := m.db.PendingDeletions()
	if err != nil {
		return err
	}
	selected := make(map[string]bool, len(batch))
	for _, file := range batch {
		selected[file.ID] = true
	}
	var resolved []string
	var failures []error
	for _, file := range files {
		if batch != nil && !selected[file.ID] {
			continue
		}
		if err := resolveDeletion(file); err != nil {
			failures = append(failures, err)
			continue
		}
		resolved = append(resolved, file.ID)
	}
	return errors.Join(errors.Join(failures...), m.db.ForgetDeletions(resolved))
}

func resolveDeletion(file storage.StagedDeletion) error {
	if uuid.Validate(file.ID) != nil || !filepath.IsAbs(file.Original) {
		return fmt.Errorf("无效的文件暂存记录 %q", file.ID)
	}
	temporary := stagedPath(file)
	info, err := os.Lstat(temporary)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("暂存路径不是普通文件: %s", temporary)
	}
	if _, err := os.Lstat(file.Original); !os.IsNotExist(err) {
		return fmt.Errorf("无法恢复原路径，文件保留在 %s", temporary)
	}
	if file.Deleted {
		return os.Remove(temporary)
	}
	return os.Rename(temporary, file.Original)
}

func planTaskDeletion(task *model.DownloadTask, root string, deleteFile bool) ([]storage.StagedDeletion, error) {
	if task.TempDir != "" {
		if err := os.RemoveAll(task.TempDir); err != nil {
			return nil, err
		}
	}
	if root != "" && task.ID != "" && filepath.IsLocal(task.ID) && filepath.Base(task.ID) == task.ID && task.ID != "." {
		if err := os.RemoveAll(filepath.Join(root, ".temp", task.ID)); err != nil {
			return nil, err
		}
	}
	if !deleteFile {
		return nil, nil
	}
	target := task.FilePath
	if target == "" && root != "" && filepath.IsLocal(task.RelativePath) {
		target = filepath.Join(root, task.RelativePath)
	}
	if target == "" {
		return nil, nil
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return nil, err
	}
	var staged []storage.StagedDeletion
	for _, path := range []string{target + ".part", target} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil && !info.Mode().IsRegular() {
			err = fmt.Errorf("路径不是普通文件: %s", path)
		}
		if err != nil {
			return nil, err
		}
		staged = append(staged, storage.StagedDeletion{ID: uuid.NewString(), TaskID: task.ID, Original: path})
	}
	return staged, nil
}

// CleanupUserTasks cancels all running tasks of a user and removes them from memory & scheduler
func (m *Manager) CleanupUserTasks(userID string, deleteFiles bool) error {
	tasks, err := m.db.GetTasksByUser(userID)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	_, err = m.DeleteTasks(ids, deleteFiles)
	return err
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
	activeCount := len(m.activeTasks)
	for _, at := range m.activeTasks {
		at.mu.Lock()
		if at.task != nil && at.task.Status == model.StatusMerging && (at.task.SourceName == "本地合并" || at.task.SourceURL == "") {
			at.task.Status = model.StatusFailed
			at.task.ErrorMsg = "服务关闭导致合并中断，请重新发起合并"
			at.task.SpeedBytesSec = 0
		} else if at.task != nil && (at.task.Status == model.StatusDownloading || at.task.Status == model.StatusMerging) {
			at.task.Status = model.StatusPaused
		}
		at.mu.Unlock()
		at.cancel()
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
		slog.Warn("shutdown timed out waiting for active tasks to stop", "active", activeCount)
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

	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, at := range m.activeTasks {
		at.mu.Lock()
		snapshot := *at.task
		at.mu.Unlock()
		m.saveTask(&snapshot)
	}
}
