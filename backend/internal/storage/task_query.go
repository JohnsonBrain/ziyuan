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

	return s.queryTasksNoLock("SELECT " + taskQueryCols + " FROM download_tasks ORDER BY priority DESC, created_at DESC, id DESC")
}

func (s *DB) GetTasksByUser(userID string) ([]*model.DownloadTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.queryTasksNoLock("SELECT "+taskQueryCols+" FROM download_tasks WHERE user_id = ? ORDER BY priority DESC, created_at DESC, id DESC", userID)
}

func (s *DB) queryTasksNoLock(query string, args ...any) ([]*model.DownloadTask, error) {
	settings := s.getSettingsNoLock()
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := []*model.DownloadTask{}
	for rows.Next() {
		t, err := scanTaskRow(rows, settings.DownloadDir)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// Pagination bounds for the task list. The page size cap keeps a single request
// from serialising an arbitrarily large slice of the download_tasks table.
const (
	maxTaskPageSize = 500
	maxTaskPage     = 100000
)

type TaskPageQuery struct {
	UserID, Status, Keyword string
	SortBy, Order           string
	Page, Limit             int
}

type TaskPage struct {
	Tasks  []*model.DownloadTask `json:"tasks"`
	Total  int                   `json:"total"`
	Page   int                   `json:"page"`
	Limit  int                   `json:"limit"`
	Counts TaskCountsSummary     `json:"counts"`
}

// Use fixed SQL fragments only. The unique tie-breaker keeps page boundaries stable.
func (q TaskPageQuery) orderSQL() string {
	dir := " DESC"
	if q.Order == "asc" {
		dir = " ASC"
	}
	byTime := "created_at" + dir + ", id" + dir
	switch q.SortBy {
	case "createdAt":
		return byTime
	case "progress":
		return "progress" + dir + ", " + byTime
	case "size":
		return "total_bytes" + dir + ", " + byTime
	case "speed":
		return "speed_bytes_sec" + dir + ", " + byTime
	default:
		return "priority DESC, created_at DESC, id DESC"
	}
}

func (s *DB) GetTaskPage(q TaskPageQuery) (TaskPage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	userID, status, keyword := q.UserID, q.Status, strings.TrimSpace(q.Keyword)
	counts, err := s.taskCountsNoLock(userID)
	if err != nil {
		return TaskPage{}, err
	}
	result := TaskPage{
		Tasks: []*model.DownloadTask{}, Counts: counts,
		Page: min(max(q.Page, 1), maxTaskPage), Limit: min(max(q.Limit, 1), maxTaskPageSize),
	}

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

	if keyword != "" {
		kwPattern := "%" + escapeSQLLike(keyword) + "%"
		whereClauses = append(whereClauses, "(title LIKE ? ESCAPE '\\' OR episode LIKE ? ESCAPE '\\' OR source_name LIKE ? ESCAPE '\\')")
		args = append(args, kwPattern, kwPattern, kwPattern)
	}

	whereSQL := ""
	if len(whereClauses) > 0 {
		whereSQL = "WHERE " + strings.Join(whereClauses, " AND ")
	}

	// The tab summary already contains the unfiltered totals for these views.
	switch {
	case keyword == "" && status == "":
		result.Total = counts.All
	case keyword == "" && status == "completed":
		result.Total = counts.Completed
	case keyword == "" && status == "failed":
		result.Total = counts.Failed
	default:
		if err := s.db.QueryRow("SELECT COUNT(*) FROM download_tasks "+whereSQL, args...).Scan(&result.Total); err != nil {
			return TaskPage{}, err
		}
	}
	offset := (result.Page - 1) * result.Limit
	if offset >= result.Total {
		return result, nil
	}
	querySQL := "SELECT " + taskQueryCols + " FROM download_tasks " + whereSQL + " ORDER BY " + q.orderSQL() + " LIMIT ? OFFSET ?"
	result.Tasks, err = s.queryTasksNoLock(querySQL, append(args, result.Limit, offset)...)
	return result, err
}

type TaskCountsSummary struct {
	All         int `json:"all"`
	Downloading int `json:"downloading"`
	Completed   int `json:"completed"`
	Failed      int `json:"failed"`
	Other       int `json:"other"`
}

func (s *DB) taskCountsNoLock(userID string) (TaskCountsSummary, error) {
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

type PlaylistEntry struct {
	ID           string `json:"id"`
	Episode      string `json:"episode"`
	RelativePath string `json:"relativePath"`
}

// CompletedPlaylist reads only playback fields, without a fuzzy search or page cap.
func (s *DB) CompletedPlaylist(userID, title string) ([]PlaylistEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	dir := s.getSettingsNoLock().DownloadDir
	rows, err := s.db.Query(`SELECT id, episode, COALESCE(relative_path,''), file_path FROM download_tasks
        WHERE user_id=? AND title=? AND status='completed' ORDER BY episode, id`, userID, title)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []PlaylistEntry{}
	for rows.Next() {
		var entry PlaylistEntry
		var path string
		if err := rows.Scan(&entry.ID, &entry.Episode, &entry.RelativePath, &path); err != nil {
			return nil, err
		}
		if strings.TrimSpace(entry.RelativePath) == "" {
			entry.RelativePath = computeTaskRelativePath(path, dir)
		}
		if entry.RelativePath != "" {
			entries = append(entries, entry)
		}
	}
	return entries, rows.Err()
}
