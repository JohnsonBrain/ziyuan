package storage

import (
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

// BatchUpdateTaskProgress updates download metrics for multiple tasks in a single SQLite transaction,
// reducing N disk fsync flushes to a single atomic flush.
func (s *DB) BatchUpdateTaskProgress(tasks []*model.DownloadTask) error {
	if len(tasks) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		UPDATE download_tasks 
		SET status = ?, progress = ?, downloaded_segments = ?, total_segments = ?, total_bytes = ?, speed_bytes_sec = ?, updated_at = ?
		WHERE id = ?
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, t := range tasks {
		if _, err := stmt.Exec(t.Status, t.Progress, t.DownloadedSegments, t.TotalSegments, t.TotalBytes, t.SpeedBytesSec, now, t.ID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// BatchUpdateTaskMetrics persists live download metrics without touching the status
// column. It is used by the 5-second speed ticker: persisting a stale status snapshot
// could otherwise overwrite a concurrent pause/failure with an outdated "downloading".
func (s *DB) BatchUpdateTaskMetrics(tasks []*model.DownloadTask) error {
	if len(tasks) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		UPDATE download_tasks 
		SET progress = ?, downloaded_segments = ?, total_segments = ?, total_bytes = ?, speed_bytes_sec = ?, updated_at = ?
		WHERE id = ? AND status = 'downloading'
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, t := range tasks {
		if _, err := stmt.Exec(t.Progress, t.DownloadedSegments, t.TotalSegments, t.TotalBytes, t.SpeedBytesSec, now, t.ID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// BatchSaveTasks inserts or updates multiple download tasks in a single SQLite transaction using UPSERT,
// reducing fsync overhead from N disk flushes to a single atomic flush without index rebuilding thrashing.
func (s *DB) BatchSaveTasks(tasks []*model.DownloadTask) error {
	return s.SaveDownloadBatch(tasks, nil, "", "", "")
}

const PendingBatchPrefix = "pending:"

// SaveDownloadBatch assigns reused episodes and inserts new ones atomically, so
// a finishing worker can never claim a partially assembled batch.
func (s *DB) SaveDownloadBatch(tasks []*model.DownloadTask, reusedIDs []string, batchID, userID, title string) error {
	if len(tasks) == 0 && len(reusedIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.getSettingsNoLock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if batchID != "" && !strings.HasPrefix(batchID, PendingBatchPrefix) {
		if _, err := tx.Exec(`UPDATE download_tasks SET auto_merge_batch_id = ?
			WHERE auto_merge_batch_id = ? AND user_id = ? AND title = ?`, batchID, PendingBatchPrefix+batchID, userID, title); err != nil {
			return err
		}
	}
	for _, id := range reusedIDs {
		if _, err := tx.Exec("UPDATE download_tasks SET auto_merge_batch_id = ? WHERE id = ?", batchID, id); err != nil {
			return err
		}
	}

	stmt, err := tx.Prepare(`
		INSERT INTO download_tasks 
		(id, user_id, username, title, episode, source_name, source_url, file_path, relative_path, temp_dir, status, priority, total_segments, downloaded_segments, total_bytes, speed_bytes_sec, progress, error_msg, auto_merge_batch_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			user_id = excluded.user_id,
			username = excluded.username,
			title = excluded.title,
			episode = excluded.episode,
			source_name = excluded.source_name,
			source_url = excluded.source_url,
			file_path = excluded.file_path,
			relative_path = CASE WHEN excluded.relative_path != '' THEN excluded.relative_path ELSE download_tasks.relative_path END,
			temp_dir = excluded.temp_dir,
			status = excluded.status,
			priority = excluded.priority,
			total_segments = excluded.total_segments,
			downloaded_segments = excluded.downloaded_segments,
			total_bytes = excluded.total_bytes,
			speed_bytes_sec = excluded.speed_bytes_sec,
			progress = excluded.progress,
			error_msg = excluded.error_msg,
			auto_merge_batch_id = CASE WHEN excluded.auto_merge_batch_id != '' THEN excluded.auto_merge_batch_id ELSE download_tasks.auto_merge_batch_id END,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now()
	for _, task := range tasks {
		task.ErrorMsg = SanitizeTaskErrorMsg(task.ErrorMsg)
		if strings.TrimSpace(task.RelativePath) == "" {
			task.RelativePath = computeTaskRelativePath(task.FilePath, settings.DownloadDir)
		}
		if task.CreatedAt.IsZero() {
			task.CreatedAt = now
		}
		task.UpdatedAt = now
		if _, err := stmt.Exec(
			task.ID, task.UserID, task.Username, task.Title, task.Episode, task.SourceName, task.SourceURL, task.FilePath, task.RelativePath, task.TempDir,
			task.Status, task.Priority, task.TotalSegments, task.DownloadedSegments, task.TotalBytes, task.SpeedBytesSec,
			task.Progress, task.ErrorMsg, task.AutoMergeBatchID, task.CreatedAt, task.UpdatedAt,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}
