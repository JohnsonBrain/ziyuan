package storage

import (
	"sort"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

// GetTasksByAutoMergeBatchID finds all download tasks assigned to a specific batch
func (s *DB) GetTasksByAutoMergeBatchID(batchID string) ([]*model.DownloadTask, error) {
	if batchID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT `+taskQueryCols+` 
		FROM download_tasks 
		WHERE auto_merge_batch_id = ? 
		ORDER BY created_at ASC
	`, batchID)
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

// ClearAutoMergeBatchID clears the batch ID to prevent duplicate automatic merges
func (s *DB) ClearAutoMergeBatchID(batchID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE download_tasks SET auto_merge_batch_id = '' WHERE auto_merge_batch_id = ?", batchID)
	return err
}

// RestoreAutoMergeBatchID re-associates the given tasks with a batch after an automatic
// merge failed. ClaimAutoMergeBatch clears the IDs up front to atomically prevent
// duplicate merges, so a failure must put them back or the batch is lost forever.
func (s *DB) RestoreAutoMergeBatchID(batchID string, taskIDs []string) error {
	if batchID == "" || len(taskIDs) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE download_tasks SET auto_merge_batch_id = ? WHERE id = ? AND COALESCE(auto_merge_batch_id, '') = ''")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range taskIDs {
		if _, err := stmt.Exec(batchID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ClaimAutoMergeBatch atomically checks if all tasks for a batch are completed,
// clears the batch ID in an exclusive transaction to prevent concurrent dual triggers,
// and returns the completed task IDs sorted naturally by episode order.
// When userID is non-empty the batch is scoped to that owner, so a batch id leaked by
// one user cannot be claimed by another.
func (s *DB) ClaimAutoMergeBatch(batchID, userID string) (taskIDs []string, claimed bool, err error) {
	if batchID == "" || strings.HasPrefix(batchID, PendingBatchPrefix) {
		return nil, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// The batch id is supplied by the client when tasks are created, so it must never
	// be trusted to identify a merge group on its own: scope every query to the owner.
	// Without this, a user who learns another user's batch id can claim it and merge
	// other people's episodes into their own folder.
	batchWhere := "auto_merge_batch_id = ?"
	batchArgs := []any{batchID}
	if userID != "" {
		batchWhere += " AND user_id = ?"
		batchArgs = append(batchArgs, userID)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	// Query all tasks belonging to this batch
	rows, err := tx.Query(`
		SELECT id, episode, created_at, status 
		FROM download_tasks 
		WHERE `+batchWhere+`
		ORDER BY created_at ASC
	`, batchArgs...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	type batchItem struct {
		id        string
		episode   string
		createdAt time.Time
	}

	var items []batchItem
	allCompleted := true
	for rows.Next() {
		var item batchItem
		var status string
		if err := rows.Scan(&item.id, &item.episode, &item.createdAt, &status); err != nil {
			return nil, false, err
		}
		items = append(items, item)
		if model.TaskStatus(status) != model.StatusCompleted {
			allCompleted = false
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	rows.Close()

	if len(items) < 2 || !allCompleted {
		// Not all completed or batch has fewer than 2 episodes
		return nil, false, nil
	}

	// Atomically clear the batch ID in this transaction
	res, err := tx.Exec("UPDATE download_tasks SET auto_merge_batch_id = '' WHERE "+batchWhere, batchArgs...)
	if err != nil {
		return nil, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return nil, false, err
	}

	if err := tx.Commit(); err != nil {
		return nil, false, err
	}

	// Natural sort by episode number, falling back to creation time and raw episode name
	sort.SliceStable(items, func(i, j int) bool {
		numI := extractEpisodeNumber(items[i].episode)
		numJ := extractEpisodeNumber(items[j].episode)
		if numI >= 0 && numJ >= 0 && numI != numJ {
			return numI < numJ
		}
		if !items[i].createdAt.Equal(items[j].createdAt) {
			return items[i].createdAt.Before(items[j].createdAt)
		}
		return items[i].episode < items[j].episode
	})

	var ids []string
	for _, it := range items {
		ids = append(ids, it.id)
	}

	return ids, true, nil
}
