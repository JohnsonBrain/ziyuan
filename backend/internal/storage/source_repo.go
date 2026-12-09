package storage

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"ziyuan-backend/internal/model"
)

// Sources operations

func (s *DB) GetAllSources(onlyEnabled bool) ([]model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query := "SELECT id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms, last_check_at FROM sources"
	if onlyEnabled {
		query += " WHERE enabled = 1"
	}
	query += " ORDER BY CASE WHEN latency_ms > 0 THEN 0 WHEN last_check_at IS NULL THEN 1 ELSE 2 END, latency_ms ASC, total_resources DESC"

	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Source
	for rows.Next() {
		var src model.Source
		var catStr sql.NullString
		var enabledInt int
		var lastCheck sql.NullTime

		err := rows.Scan(
			&src.ID,
			&src.Name,
			&src.API,
			&src.APIType,
			&src.Speed,
			&src.Uptime,
			&src.TotalResources,
			&catStr,
			&enabledInt,
			&src.LatencyMs,
			&lastCheck,
		)
		if err != nil {
			continue
		}
		src.Enabled = enabledInt == 1
		if lastCheck.Valid {
			src.LastCheckAt = lastCheck.Time
		}
		if catStr.Valid && catStr.String != "" {
			_ = json.Unmarshal([]byte(catStr.String), &src.Categories)
		}
		list = append(list, src)
	}
	return list, nil
}

func (s *DB) GetSourceByID(id string) (*model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var src model.Source
	var catStr sql.NullString
	var enabledInt int
	var lastCheck sql.NullTime

	err := s.db.QueryRow(`SELECT id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms, last_check_at 
		FROM sources WHERE id = ?`, id).Scan(
		&src.ID,
		&src.Name,
		&src.API,
		&src.APIType,
		&src.Speed,
		&src.Uptime,
		&src.TotalResources,
		&catStr,
		&enabledInt,
		&src.LatencyMs,
		&lastCheck,
	)
	if err != nil {
		return nil, err
	}
	src.Enabled = enabledInt == 1
	if lastCheck.Valid {
		src.LastCheckAt = lastCheck.Time
	}
	if catStr.Valid && catStr.String != "" {
		_ = json.Unmarshal([]byte(catStr.String), &src.Categories)
	}
	return &src, nil
}

func (s *DB) ToggleSource(id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	val := 0
	if enabled {
		val = 1
	}
	_, err := s.db.Exec("UPDATE sources SET enabled = ? WHERE id = ?", val, id)
	return err
}

func (s *DB) BatchToggleSources(ids []string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) == 0 {
		return nil
	}

	val := 0
	if enabled {
		val = 1
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE sources SET enabled = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range ids {
		if _, err := stmt.Exec(val, id); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *DB) UpdateSourceLatency(id string, latencyMs int64, totalResources ...int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(totalResources) > 0 && totalResources[0] > 0 {
		_, err := s.db.Exec("UPDATE sources SET latency_ms = ?, total_resources = ?, last_check_at = ? WHERE id = ?", latencyMs, totalResources[0], time.Now(), id)
		return err
	}
	_, err := s.db.Exec("UPDATE sources SET latency_ms = ?, last_check_at = ? WHERE id = ?", latencyMs, time.Now(), id)
	return err
}

func (s *DB) AddSource(src model.Source) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if src.ID == "" {
		hash := md5.Sum([]byte(src.API))
		src.ID = hex.EncodeToString(hash[:8])
	}
	catBytes, _ := json.Marshal(src.Categories)
	enabledInt := 0
	if src.Enabled {
		enabledInt = 1
	}
	if src.LatencyMs == 0 {
		src.LatencyMs = -1
	}

	_, err := s.db.Exec(`
		INSERT OR REPLACE INTO sources (id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, src.ID, src.Name, src.API, src.APIType, src.Speed, src.Uptime, src.TotalResources, string(catBytes), enabledInt, src.LatencyMs)
	return err
}

func (s *DB) DeleteSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM sources WHERE id = ?", id)
	return err
}

func (s *DB) BatchDeleteSources(ids []string) (int64, error) {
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

	stmt, err := tx.Prepare("DELETE FROM sources WHERE id = ?")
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

func (s *DB) BatchDisableOfflineSources() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec("UPDATE sources SET enabled = 0 WHERE enabled = 1 AND last_check_at IS NOT NULL AND latency_ms <= 0")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
