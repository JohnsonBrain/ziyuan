package storage

type StagedDeletion struct {
	ID       string
	TaskID   string
	Original string
	Deleted  bool
}

func (s *DB) RecordDeletions(files []StagedDeletion) error {
	if len(files) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, file := range files {
		if _, err := tx.Exec("INSERT INTO staged_deletions (id, task_id, original) VALUES (?, ?, ?)", file.ID, file.TaskID, file.Original); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *DB) PendingDeletions() ([]StagedDeletion, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT staged.id, staged.task_id, staged.original, task.id IS NULL
		FROM staged_deletions staged LEFT JOIN download_tasks task ON task.id = staged.task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []StagedDeletion
	for rows.Next() {
		var file StagedDeletion
		if err := rows.Scan(&file.ID, &file.TaskID, &file.Original, &file.Deleted); err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

func (s *DB) ForgetDeletions(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.execBatchIDs("DELETE FROM staged_deletions WHERE id = ?", ids)
	return err
}
