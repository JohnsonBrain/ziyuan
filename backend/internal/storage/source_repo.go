package storage

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
)

func (s *DB) SourceRevision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sourceRevision
}

// ListSearchSources reads only the fields needed for search. An explicit list
// keeps the caller's priority, while automatic selection prefers fast sources.
func (s *DB) ListSearchSources(ids []string) ([]model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query := "SELECT id, name, api_url, COALESCE(latency_ms, -1) FROM sources WHERE enabled = 1"
	args := make([]any, len(ids))
	if len(ids) > 0 {
		query += " AND id IN (" + strings.Repeat("?,", len(ids)-1) + "?)"
		for i, id := range ids {
			args[i] = id
		}
	} else {
		query += " ORDER BY CASE WHEN latency_ms > 0 THEN 0 WHEN last_check_at IS NULL THEN 1 ELSE 2 END," +
			" CASE WHEN latency_ms > 0 THEN latency_ms END, COALESCE(total_resources, 0) DESC, id"
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Source
	byID := make(map[string]model.Source, len(ids))
	for rows.Next() {
		src := model.Source{Enabled: true}
		if err := rows.Scan(&src.ID, &src.Name, &src.API, &src.LatencyMs); err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			list = append(list, src)
		} else {
			byID[src.ID] = src
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if src, ok := byID[id]; ok {
			list = append(list, src)
			delete(byID, id)
		}
	}
	return list, nil
}

func (s *DB) GetAllSources(onlyEnabled bool) ([]model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	query := "SELECT " + sourceColumns + " FROM sources"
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
			return nil, err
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
	return list, rows.Err()
}

const sourceColumns = `id, name, api_url, COALESCE(api_type,'json'), COALESCE(speed,''), COALESCE(uptime,''),
	COALESCE(total_resources,0), categories, COALESCE(enabled,0), COALESCE(latency_ms,-1), last_check_at`

func (s *DB) GetSourceByID(id string) (*model.Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var src model.Source
	var catStr sql.NullString
	var enabledInt int
	var lastCheck sql.NullTime

	err := s.db.QueryRow("SELECT "+sourceColumns+" FROM sources WHERE id = ?", id).Scan(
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

	return s.changeSource("UPDATE sources SET enabled = ? WHERE id = ?", enabled, id)
}

func (s *DB) changeSource(query string, args ...any) error {
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	s.sourceRevision++
	return nil
}

func (s *DB) BatchToggleSources(ids []string, enabled bool) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	affected, err := s.execBatchIDs("UPDATE sources SET enabled = ?2 WHERE id = ?1", ids, enabled)
	if affected > 0 {
		s.sourceRevision++
	}
	return affected, err
}

func (s *DB) UpdateSourceLatency(src model.Source, started time.Time, latencyMs int64, totalResources *int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	result, err := s.db.Exec(`UPDATE sources SET latency_ms = ?, total_resources = COALESCE(?, total_resources), last_check_at = ?
		WHERE id = ? AND api_url = ? AND (last_check_at IS NULL OR last_check_at <= ?)`,
		latencyMs, totalResources, started, src.ID, src.API, started)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return nil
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

	return s.changeSource(`
		INSERT INTO sources (id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING
	`, src.ID, src.Name, src.API, src.APIType, src.Speed, src.Uptime, src.TotalResources, string(catBytes), enabledInt, src.LatencyMs)
}

type SourceImport struct {
	Source  model.Source
	Enabled *bool
}

func (s *DB) ImportSources(items []SourceImport) error {
	if len(items) == 0 {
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
		INSERT INTO sources (id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, COALESCE(?, 1), COALESCE(NULLIF(?, 0), -1))
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, api_url = excluded.api_url, api_type = excluded.api_type,
			speed = excluded.speed, uptime = excluded.uptime, total_resources = excluded.total_resources,
			categories = excluded.categories, enabled = COALESCE(?9, sources.enabled),
			latency_ms = CASE WHEN ?10 = 0 AND sources.api_url = excluded.api_url THEN sources.latency_ms ELSE excluded.latency_ms END,
			last_check_at = CASE WHEN sources.api_url = excluded.api_url THEN sources.last_check_at END`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, item := range items {
		src := item.Source
		categories, err := json.Marshal(src.Categories)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(src.ID, src.Name, src.API, src.APIType, src.Speed, src.Uptime, src.TotalResources, string(categories), item.Enabled, src.LatencyMs); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.sourceRevision++
	return nil
}

func (s *DB) DeleteSource(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.changeSource("DELETE FROM sources WHERE id = ?", id)
}

func (s *DB) BatchDeleteSources(ids []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	affected, err := s.execBatchIDs("DELETE FROM sources WHERE id = ?", ids)
	if affected > 0 {
		s.sourceRevision++
	}
	return affected, err
}

func (s *DB) BatchDisableOfflineSources() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec("UPDATE sources SET enabled = 0 WHERE enabled = 1 AND last_check_at IS NOT NULL AND latency_ms <= 0")
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if affected > 0 {
		s.sourceRevision++
	}
	return affected, err
}

// An imported latency without a local check does not establish availability.
const sourceStatsQuery = `SELECT COUNT(*), COUNT(*) FILTER (WHERE enabled = 1),
    COUNT(*) FILTER (WHERE enabled = 1 AND last_check_at IS NOT NULL),
    COUNT(*) FILTER (WHERE enabled = 1 AND last_check_at IS NOT NULL AND latency_ms > 0),
    CAST(COALESCE(AVG(latency_ms) FILTER (WHERE enabled = 1 AND last_check_at IS NOT NULL AND latency_ms > 0), 0) AS INTEGER)
    FROM sources`

func (s *DB) GetSourceStats() (model.SourceStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var stats model.SourceStats
	err := s.db.QueryRow(sourceStatsQuery).Scan(&stats.TotalSources, &stats.EnabledSources, &stats.CheckedSources, &stats.OnlineSources, &stats.AverageLatencyMs)
	return stats, err
}
