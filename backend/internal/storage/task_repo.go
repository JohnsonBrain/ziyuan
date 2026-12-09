package storage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

func SanitizeTaskErrorMsg(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	if strings.Contains(msg, "<") && strings.Contains(msg, ">") {
		re := regexp.MustCompile(`<[^>]*>`)
		msg = re.ReplaceAllString(msg, " ")
		msg = strings.Join(strings.Fields(msg), " ")
	}
	runes := []rune(msg)
	if len(runes) > 300 {
		return string(runes[:297]) + "..."
	}
	return msg
}

// Download Tasks operations

const taskQueryCols = `id, user_id, username, title, episode, source_name, source_url, file_path, temp_dir, status, priority, total_segments, downloaded_segments, total_bytes, speed_bytes_sec, progress, error_msg, auto_merge_batch_id, created_at, updated_at, relative_path`

func scanTaskRow(scanner interface{ Scan(...any) error }, downloadDir string) (*model.DownloadTask, error) {
	var t model.DownloadTask
	var errMsg sql.NullString
	var autoMergeID sql.NullString
	var relPath sql.NullString
	err := scanner.Scan(
		&t.ID,
		&t.UserID,
		&t.Username,
		&t.Title,
		&t.Episode,
		&t.SourceName,
		&t.SourceURL,
		&t.FilePath,
		&t.TempDir,
		&t.Status,
		&t.Priority,
		&t.TotalSegments,
		&t.DownloadedSegments,
		&t.TotalBytes,
		&t.SpeedBytesSec,
		&t.Progress,
		&errMsg,
		&autoMergeID,
		&t.CreatedAt,
		&t.UpdatedAt,
		&relPath,
	)
	if err != nil {
		return nil, err
	}
	if errMsg.Valid {
		t.ErrorMsg = errMsg.String
	}
	if autoMergeID.Valid {
		t.AutoMergeBatchID = autoMergeID.String
	}
	if relPath.Valid && strings.TrimSpace(relPath.String) != "" {
		t.RelativePath = relPath.String
	} else {
		// Legacy row written before relative_path was persisted.
		t.RelativePath = computeTaskRelativePath(t.FilePath, downloadDir)
	}
	return &t, nil
}

func (s *DB) SaveTask(task *model.DownloadTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	task.ErrorMsg = SanitizeTaskErrorMsg(task.ErrorMsg)
	if strings.TrimSpace(task.RelativePath) == "" {
		settings := s.getSettingsNoLock()
		task.RelativePath = computeTaskRelativePath(task.FilePath, settings.DownloadDir)
	}

	now := time.Now()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now

	_, err := s.db.Exec(`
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
	`, task.ID, task.UserID, task.Username, task.Title, task.Episode, task.SourceName, task.SourceURL, task.FilePath, task.RelativePath, task.TempDir,
		task.Status, task.Priority, task.TotalSegments, task.DownloadedSegments, task.TotalBytes, task.SpeedBytesSec,
		task.Progress, task.ErrorMsg, task.AutoMergeBatchID, task.CreatedAt, task.UpdatedAt)
	return err
}

// UpdateTaskProgress efficiently updates only download metrics without rebuilding secondary indexes
func (s *DB) UpdateTaskProgress(id string, status model.TaskStatus, progress float64, downloadedSegs int, totalSegs int, totalBytes int64, speed int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(`
		UPDATE download_tasks 
		SET status = ?, progress = ?, downloaded_segments = ?, total_segments = ?, total_bytes = ?, speed_bytes_sec = ?, updated_at = ?
		WHERE id = ?
	`, status, progress, downloadedSegs, totalSegs, totalBytes, speed, time.Now(), id)
	return err
}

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
		WHERE id = ?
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
	if len(tasks) == 0 {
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

// backfillTaskRelativePaths persists relative_path for legacy rows so playback URLs stay
// stable even if the administrator later changes the download root directory.
func (s *DB) backfillTaskRelativePaths() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, err := s.getSettingsFromDB()
	if err != nil {
		// Never persist relative paths computed from fallback settings.
		return fmt.Errorf("read settings for relative_path backfill: %w", err)
	}

	rows, err := s.db.Query("SELECT id, file_path FROM download_tasks WHERE relative_path IS NULL OR relative_path = ''")
	if err != nil {
		return err
	}

	type relUpdate struct {
		id  string
		rel string
	}
	var updates []relUpdate
	for rows.Next() {
		var id, filePath string
		if scanErr := rows.Scan(&id, &filePath); scanErr != nil {
			continue
		}
		if rel := computeTaskRelativePath(filePath, settings.DownloadDir); rel != "" {
			updates = append(updates, relUpdate{id: id, rel: rel})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(updates) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE download_tasks SET relative_path = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, u := range updates {
		if _, err := stmt.Exec(u.rel, u.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FindTaskByStoredRelativePath resolves a task by its persisted relative path. It is used
// by the media handler as a fallback when the configured download root changed after the
// file was written, so previously completed videos remain playable without moving files.
// Empty userID means "any user" (admin only callers).
func (s *DB) FindTaskByStoredRelativePath(relPath, userID string) (*model.DownloadTask, error) {
	cleanRel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath))), "./")
	if cleanRel == "" || cleanRel == "." {
		return nil, sql.ErrNoRows
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	settings := s.getSettingsNoLock()
	var row *sql.Row
	if userID != "" {
		row = s.db.QueryRow("SELECT "+taskQueryCols+" FROM download_tasks WHERE user_id = ? AND relative_path = ? LIMIT 1", userID, cleanRel)
	} else {
		row = s.db.QueryRow("SELECT "+taskQueryCols+" FROM download_tasks WHERE relative_path = ? LIMIT 1", cleanRel)
	}
	return scanTaskRow(row, settings.DownloadDir)
}

func computeTaskRelativePath(filePath, baseDir string) string {
	cleanPath := strings.TrimSpace(filePath)
	if cleanPath == "" {
		return ""
	}
	absBase, _ := filepath.Abs(baseDir)
	absFile, _ := filepath.Abs(cleanPath)
	if rel, err := filepath.Rel(absBase, absFile); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(cleanPath)
}

// GetPendingTasks queries only pending tasks ordered by priority and creation time using SQLite indices,
// preventing heavy full-table scans during frequent task scheduling.
func (s *DB) GetPendingTasks(limit int) ([]*model.DownloadTask, error) {
	if limit <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks 
		WHERE status = 'pending' 
		ORDER BY priority DESC, created_at ASC 
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

func (s *DB) GetAllTasks() ([]*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT ` + taskQueryCols + ` 
		FROM download_tasks ORDER BY priority DESC, created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

func (s *DB) GetTasksByUser(userID string) ([]*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks WHERE user_id = ? ORDER BY priority DESC, created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, nil
}

// GetTasksFiltered retrieves tasks with optional filtering by status, keyword, and user, supporting pagination
// Pagination bounds for the task list. The page size cap keeps a single request
// from serialising an arbitrarily large slice of the download_tasks table.
const (
	maxTaskPageSize = 500
	maxTaskPage     = 100000
)

func (s *DB) GetTasksFiltered(userID, status, keyword string, page, limit int) ([]*model.DownloadTask, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var whereClauses []string
	var args []any

	if userID != "" {
		whereClauses = append(whereClauses, "user_id = ?")
		args = append(args, userID)
	}

	if status == "active" {
		whereClauses = append(whereClauses, "status IN ('downloading', 'merging', 'pending')")
	} else if status != "" {
		whereClauses = append(whereClauses, "status = ?")
		args = append(args, status)
	}

	if kw := strings.TrimSpace(keyword); kw != "" {
		kwPattern := "%" + escapeSQLLike(kw) + "%"
		whereClauses = append(whereClauses, "(title LIKE ? ESCAPE '\\' OR episode LIKE ? ESCAPE '\\' OR source_name LIKE ? ESCAPE '\\')")
		args = append(args, kwPattern, kwPattern, kwPattern)
	}

	whereSQL := ""
	if len(whereClauses) > 0 {
		whereSQL = "WHERE " + strings.Join(whereClauses, " AND ")
	}

	var total int
	countSQL := "SELECT COUNT(*) FROM download_tasks " + whereSQL
	if err := s.db.QueryRow(countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Clamp client-supplied pagination before it reaches SQL: an unbounded limit
	// loads the whole table into memory and (page-1)*limit overflows int on absurd
	// inputs, which SQLite then interprets as "no limit at all".
	if page < 1 {
		page = 1
	}
	if page > maxTaskPage {
		page = maxTaskPage
	}
	querySQL := "SELECT " + taskQueryCols + " FROM download_tasks " + whereSQL + " ORDER BY priority DESC, created_at DESC"
	if limit > 0 {
		if limit > maxTaskPageSize {
			limit = maxTaskPageSize
		}
		offset := (page - 1) * limit
		querySQL += " LIMIT ? OFFSET ?"
		args = append(args, limit, offset)
	}

	rows, err := s.db.Query(querySQL, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	settings := s.getSettingsNoLock()
	var list []*model.DownloadTask
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err == nil {
			list = append(list, t)
		}
	}
	return list, total, nil
}

type TaskCountsSummary struct {
	All         int `json:"all"`
	Downloading int `json:"downloading"`
	Completed   int `json:"completed"`
	Failed      int `json:"failed"`
	Other       int `json:"other"`
}

// GetTaskCounts returns status summary counts for all tabs in a single lightweight query
func (s *DB) GetTaskCounts(userID string) (TaskCountsSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var summary TaskCountsSummary
	query := "SELECT status, COUNT(*) FROM download_tasks"
	var args []any
	if userID != "" {
		query += " WHERE user_id = ?"
		args = append(args, userID)
	}
	query += " GROUP BY status"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return summary, err
	}
	defer rows.Close()

	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return summary, err
		}
		summary.All += count
		switch model.TaskStatus(status) {
		case model.StatusDownloading, model.StatusMerging:
			summary.Downloading += count
		case model.StatusCompleted:
			summary.Completed += count
		case model.StatusFailed:
			summary.Failed += count
		case model.StatusPaused, model.StatusPending:
			summary.Other += count
		}
	}
	return summary, nil
}

// CountUnfinishedTasks counts tasks that are not completed. Switching DownloadDir is only
// safe when this is zero: pending/paused/failed tasks keep their original absolute
// FilePath/TempDir and would resume into the old root, leaving temp dirs the new root's
// cleaner can never see.
func (s *DB) CountUnfinishedTasks() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM download_tasks WHERE status <> ?", string(model.StatusCompleted)).Scan(&count)
	return count, err
}

func (s *DB) getTaskByIDNoLock(id string) (*model.DownloadTask, error) {
	settings := s.getSettingsNoLock()
	row := s.db.QueryRow(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks WHERE id = ?
	`, id)
	return scanTaskRow(row, settings.DownloadDir)
}

func (s *DB) GetTaskByID(id string) (*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getTaskByIDNoLock(id)
}

// GetActiveTaskByUserTitleEpisode finds an active (pending, downloading, merging) download task for the given user, title, and episode.
func (s *DB) GetActiveTaskByUserTitleEpisode(userID, title, episode string) (*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var id string
	err := s.db.QueryRow(`
		SELECT id FROM download_tasks 
		WHERE user_id = ? AND title = ? AND episode = ? AND status IN ('pending', 'downloading', 'merging')
		ORDER BY created_at DESC
		LIMIT 1
	`, userID, title, episode).Scan(&id)
	if err != nil {
		return nil, err
	}

	return s.getTaskByIDNoLock(id)
}

func (s *DB) IsTaskFileOwnedByUser(relPath string, userID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	cleanRel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath))), "./")
	cleanRelBS := filepath.FromSlash(cleanRel)

	// Exact matches only. The previous LIKE suffix match was case-insensitive for ASCII
	// and, combined with case-sensitive usernames, could let a user pass the ownership
	// check for another user's path on case-insensitive filesystems.
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM download_tasks 
		WHERE user_id = ? AND (
			relative_path = ?
			OR file_path = ?
			OR file_path = ?
		)
	`, userID, cleanRel, cleanRel, cleanRelBS).Scan(&count)
	return count > 0, err
}

func (s *DB) DeleteTask(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM download_tasks WHERE id = ?", id)
	return err
}

// BatchDeleteTasks deletes multiple tasks in a single atomic SQLite transaction
func (s *DB) BatchDeleteTasks(ids []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("DELETE FROM download_tasks WHERE id = ?")
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	var affected int64
	for _, id := range ids {
		res, err := stmt.Exec(id)
		if err == nil {
			n, _ := res.RowsAffected()
			affected += n
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

func (s *DB) SetTaskPriority(id string, priority int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE download_tasks SET priority = ?, updated_at = ? WHERE id = ?", priority, time.Now(), id)
	return err
}

func (s *DB) GetMaxTaskPriority() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var maxVal sql.NullInt64
	err := s.db.QueryRow("SELECT MAX(priority) FROM download_tasks").Scan(&maxVal)
	if err != nil || !maxVal.Valid {
		return 0, err
	}
	return int(maxVal.Int64), nil
}
