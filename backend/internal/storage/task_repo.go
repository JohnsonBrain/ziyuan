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
	return s.saveTask(task, true)
}

// Worker snapshots may predate a reassignment or a successful auto-merge claim.
func (s *DB) SaveTaskState(task *model.DownloadTask) error {
	return s.saveTask(task, false)
}

func (s *DB) saveTask(task *model.DownloadTask, updateBatch bool) error {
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

	if !updateBatch {
		_, err := s.db.Exec(`UPDATE download_tasks SET
			file_path = ?, relative_path = COALESCE(NULLIF(?, ''), relative_path), temp_dir = ?, status = ?,
			total_segments = ?, downloaded_segments = ?, total_bytes = ?, speed_bytes_sec = ?,
			progress = ?, error_msg = ?, updated_at = ? WHERE id = ?`,
			task.FilePath, task.RelativePath, task.TempDir, task.Status, task.TotalSegments,
			task.DownloadedSegments, task.TotalBytes, task.SpeedBytesSec, task.Progress, task.ErrorMsg, now, task.ID)
		return err
	}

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

func (s *DB) GetActiveTaskByUserTitleEpisode(userID, title, episode string) (*model.DownloadTask, error) {
	tasks, err := s.ActiveTasksByEpisode(userID, title, []string{episode})
	if err != nil {
		return nil, err
	}
	if tasks[episode] == nil {
		return nil, sql.ErrNoRows
	}
	return tasks[episode], nil
}

// ActiveTasksByEpisode returns the latest active task for each requested name.
// Only the placeholders are interpolated. Episode names are bound as parameters.
func (s *DB) ActiveTasksByEpisode(userID, title string, episodes []string) (map[string]*model.DownloadTask, error) {
	result := make(map[string]*model.DownloadTask)
	if len(episodes) == 0 {
		return result, nil
	}
	args := make([]any, 0, len(episodes)+2)
	args = append(args, userID, title)
	for _, ep := range episodes {
		args = append(args, ep)
	}
	marks := strings.Repeat("?,", len(episodes)-1) + "?"
	s.mu.RLock()
	defer s.mu.RUnlock()
	root := s.getSettingsNoLock().DownloadDir
	rows, err := s.db.Query(`SELECT `+taskQueryCols+` FROM download_tasks
		WHERE user_id = ? AND title = ? AND episode IN (`+marks+`)
		AND status IN ('pending','downloading','merging')
		ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		task, err := scanTaskRow(rows, root)
		if err != nil {
			return nil, err
		}
		if result[task.Episode] == nil {
			result[task.Episode] = task
		}
	}
	return result, rows.Err()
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

	return s.execBatchIDs("DELETE FROM download_tasks WHERE id = ?", ids)
}

func (s *DB) execBatchIDs(query string, ids []string, extra ...any) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(query)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	var affected int64
	seen := make(map[string]bool, len(ids))
	args := append([]any{nil}, extra...)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		args[0] = id
		res, err := stmt.Exec(args...)
		if err != nil {
			return 0, err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		affected += count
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
