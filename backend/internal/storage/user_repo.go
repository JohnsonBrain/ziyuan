package storage

import (
	"database/sql"
	"runtime"
	"time"

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
)

// User CRUD operations

func (s *DB) CreateUser(u *model.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if u.ID == "" {
		u.ID = uuid.New().String()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now

	_, err := s.db.Exec(`
		INSERT INTO users (id, username, password_hash, role, status, token_version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, u.ID, u.Username, u.PasswordHash, string(u.Role), u.Status, u.TokenVersion, u.CreatedAt, u.UpdatedAt)
	return err
}

// CreateFirstUserIfEmpty inserts u as the first administrator only when the users
// table is still empty. Registration used to do CountUsers-then-CreateUser, so two
// concurrent registrations could both observe 0 users and both be promoted to admin.
// Keeping the count and the insert in one serialized transaction closes that window.
func (s *DB) CreateFirstUserIfEmpty(u *model.User) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}

	now := time.Now()
	if u.ID == "" {
		u.ID = uuid.New().String()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	u.Role = model.RoleAdmin

	if _, err := tx.Exec(`
		INSERT INTO users (id, username, password_hash, role, status, token_version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, u.ID, u.Username, u.PasswordHash, string(u.Role), u.Status, u.TokenVersion, u.CreatedAt, u.UpdatedAt); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *DB) GetUserByID(id string) (*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var u model.User
	var role string
	err := s.db.QueryRow(`
		SELECT id, username, password_hash, role, status, token_version, created_at, updated_at 
		FROM users WHERE id = ?
	`, id).Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	u.Role = model.UserRole(role)
	return &u, nil
}

func (s *DB) GetUserByUsername(username string) (*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var u model.User
	var role string
	err := s.db.QueryRow(`
		SELECT id, username, password_hash, role, status, token_version, created_at, updated_at 
		FROM users WHERE username = ? COLLATE NOCASE
	`, username).Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, err
	}
	u.Role = model.UserRole(role)
	return &u, nil
}

func (s *DB) GetAllUsers() ([]*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT id, username, password_hash, role, status, token_version, created_at, updated_at 
		FROM users ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*model.User
	for rows.Next() {
		var u model.User
		var role string
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &role, &u.Status, &u.TokenVersion, &u.CreatedAt, &u.UpdatedAt); err != nil {
			continue
		}
		u.Role = model.UserRole(role)
		users = append(users, &u)
	}
	return users, nil
}

func (s *DB) CountUsers() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	return count, err
}

func (s *DB) UpdateUserStatus(id string, status int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE users SET status = ?, updated_at = ? WHERE id = ?", status, time.Now(), id)
	return err
}

func (s *DB) UpdateUserRole(id string, role model.UserRole) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("UPDATE users SET role = ?, updated_at = ? WHERE id = ?", string(role), time.Now(), id)
	return err
}

func (s *DB) UpdateUserPassword(id string, passwordHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Bumping token_version revokes every JWT issued before this password change.
	_, err := s.db.Exec("UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ? WHERE id = ?", passwordHash, time.Now(), id)
	return err
}

func (s *DB) DeleteUser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM download_tasks WHERE user_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM watch_history WHERE user_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM users WHERE id = ?", id); err != nil {
		return err
	}

	return tx.Commit()
}

var serverStartTime = time.Now()

func (s *DB) GetAdminStats() (*model.AdminStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var stats model.AdminStats

	_ = s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&stats.TotalUsers)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM users WHERE status = 1").Scan(&stats.ActiveUsers)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM sources").Scan(&stats.TotalSources)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM sources WHERE enabled = 1").Scan(&stats.EnabledSources)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM download_tasks").Scan(&stats.TotalTasks)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM download_tasks WHERE status IN ('downloading', 'merging')").Scan(&stats.ActiveTasks)
	_ = s.db.QueryRow("SELECT COUNT(*) FROM download_tasks WHERE status = 'completed'").Scan(&stats.CompletedTasks)

	var totalBytes sql.NullInt64
	_ = s.db.QueryRow("SELECT SUM(total_bytes) FROM download_tasks WHERE status = 'completed'").Scan(&totalBytes)
	if totalBytes.Valid {
		stats.TotalStorageBytes = totalBytes.Int64
	}

	stats.UptimeSeconds = int64(time.Since(serverStartTime).Seconds())
	stats.Goroutines = runtime.NumGoroutine()

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	stats.MemoryAllocMB = float64(m.Alloc) / (1024 * 1024)

	return &stats, nil
}
