package storage

import (
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

func (s *DB) RecoverQueue() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE download_tasks SET
		status = CASE WHEN source_name = '本地合并' OR source_url = '' THEN 'failed' ELSE 'paused' END,
		error_msg = CASE WHEN source_name = '本地合并' OR source_url = '' THEN '全集合并由于服务中断，请在已完成分集中重新发起合并' ELSE error_msg END,
		speed_bytes_sec = 0, updated_at = ?
		WHERE status IN ('downloading', 'merging') OR (status = 'paused' AND (source_name = '本地合并' OR source_url = ''))`, time.Now())
	if err != nil {
		return false, err
	}
	var pending bool
	err = s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM download_tasks WHERE status = 'pending')").Scan(&pending)
	return pending, err
}

func (s *DB) PendingTaskIDs(limit int, excluded map[string]bool) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT id FROM download_tasks
		WHERE status = 'pending'
		ORDER BY priority DESC, created_at ASC
		LIMIT ?
	`, limit+len(excluded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []string
	for len(list) < limit && rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if !excluded[id] {
			list = append(list, id)
		}
	}
	return list, rows.Err()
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
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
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
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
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
		if err != nil {
			return nil, 0, err
		}
		list = append(list, t)
	}
	return list, total, rows.Err()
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
	return summary, rows.Err()
}

// UnfinishedTempFolders protects both the original task ID and the actual directory
// recorded for a resumable download. Interrupted local merges cannot be resumed.
func (s *DB) UnfinishedTempFolders() (map[string]bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, temp_dir FROM download_tasks
	  WHERE status <> 'completed' AND NOT (status = 'failed' AND source_name = '本地合并' AND source_url = '')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]bool)
	for rows.Next() {
		var id, dir string
		if err := rows.Scan(&id, &dir); err != nil {
			return nil, err
		}
		names[id] = true
		if dir != "" {
			names[filepath.Base(dir)] = true
		}
	}
	return names, rows.Err()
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

// SeriesOutputPaths includes paused and failed tasks: retries reuse their paths.
func (s *DB) SeriesOutputPaths(relativeDir string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT relative_path FROM download_tasks WHERE relative_path LIKE ? ESCAPE '\'`, escapeSQLLike(relativeDir+"/")+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, rows.Err()
}
