package storage

import (
	"database/sql"
	"time"

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
)

// SaveWatchHistory inserts or updates user watch progress
func (s *DB) SaveWatchHistory(item *model.WatchHistory) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if item.ID == "" {
		item.ID = uuid.New().String()
	}
	item.UpdatedAt = now

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`
		INSERT INTO watch_history (id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, video_title, episode_name) DO UPDATE SET
			source_name = excluded.source_name,
			progress_seconds = excluded.progress_seconds,
			duration_seconds = excluded.duration_seconds,
			poster = CASE WHEN excluded.poster != '' THEN excluded.poster ELSE watch_history.poster END,
			updated_at = excluded.updated_at
		RETURNING id, poster`,
		item.ID, item.UserID, item.VideoTitle, item.EpisodeName, item.SourceName, item.ProgressSeconds, item.DurationSeconds, item.Poster, item.UpdatedAt,
	).Scan(&item.ID, &item.Poster)
	if err != nil {
		return err
	}

	// LRU Eviction: Keep at most 150 history records per user to prevent unbounded table growth
	_, err = tx.Exec(`
		DELETE FROM watch_history 
		WHERE user_id = ? AND id NOT IN (
			SELECT id FROM watch_history 
			WHERE user_id = ? 
			ORDER BY updated_at DESC 
			LIMIT 150
		)`, item.UserID, item.UserID)

	if err != nil {
		return err
	}
	return tx.Commit()
}

// GetWatchHistory retrieves latest watch history records for a user, deduplicating episodes of the same video title.
func (s *DB) GetWatchHistory(userID string, limit int) ([]*model.WatchHistory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 || limit > 100 {
		limit = 50
	}

	rows, err := s.db.Query(`
		SELECT id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at
		FROM (
			SELECT id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at,
			       ROW_NUMBER() OVER (PARTITION BY video_title ORDER BY updated_at DESC) as rn
			FROM watch_history
			WHERE user_id = ?
		)
		WHERE rn = 1
		ORDER BY updated_at DESC
		LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*model.WatchHistory
	for rows.Next() {
		var h model.WatchHistory
		if err := rows.Scan(&h.ID, &h.UserID, &h.VideoTitle, &h.EpisodeName, &h.SourceName, &h.ProgressSeconds, &h.DurationSeconds, &h.Poster, &h.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &h)
	}
	return list, rows.Err()
}

// GetVideoWatchHistory returns an entire title when episode is empty. Otherwise
// prefer the indexed exact match, then the newest matching number across sources.
func (s *DB) GetVideoWatchHistory(userID, videoTitle, episode string) ([]*model.WatchHistory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	const query = `
		SELECT id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, poster, updated_at
		FROM watch_history WHERE user_id = ? AND video_title = ?`
	number := -1
	if episode != "" {
		var h model.WatchHistory
		err := s.db.QueryRow(query+" AND episode_name = ?", userID, videoTitle, episode).Scan(
			&h.ID, &h.UserID, &h.VideoTitle, &h.EpisodeName, &h.SourceName, &h.ProgressSeconds, &h.DurationSeconds, &h.Poster, &h.UpdatedAt)
		if err == nil {
			return []*model.WatchHistory{&h}, nil
		}
		if err != sql.ErrNoRows {
			return nil, err
		}
		number = extractEpisodeNumber(episode)
		if number < 0 {
			return []*model.WatchHistory{}, nil
		}
	}
	rows, err := s.db.Query(query+` ORDER BY updated_at DESC`, userID, videoTitle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]*model.WatchHistory, 0)
	for rows.Next() {
		var h model.WatchHistory
		if err := rows.Scan(&h.ID, &h.UserID, &h.VideoTitle, &h.EpisodeName, &h.SourceName, &h.ProgressSeconds, &h.DurationSeconds, &h.Poster, &h.UpdatedAt); err != nil {
			return nil, err
		}
		if number >= 0 {
			if extractEpisodeNumber(h.EpisodeName) == number {
				return []*model.WatchHistory{&h}, nil
			}
			continue
		}
		list = append(list, &h)
	}
	return list, rows.Err()
}

// DeleteWatchHistory removes watch history for a drama by its record ID. It reports
// whether any row was deleted so the caller can answer 404 instead of pretending that a
// nonexistent record was removed.
func (s *DB) DeleteWatchHistory(userID, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Find the video_title associated with this entry so all episode history for this drama is removed together
	res, err := s.db.Exec(`DELETE FROM watch_history WHERE user_id = ? AND video_title =
		(SELECT video_title FROM watch_history WHERE user_id = ? AND id = ?)`, userID, userID, id)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// ClearWatchHistory removes all watch history entries for a user
func (s *DB) ClearWatchHistory(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM watch_history WHERE user_id = ?", userID)
	return err
}

// CleanOldWatchHistory removes watch history older than given days across all users
func (s *DB) CleanOldWatchHistory(days int) (int64, error) {
	if days <= 0 {
		days = 90
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().AddDate(0, 0, -days)
	res, err := s.db.Exec("DELETE FROM watch_history WHERE updated_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
