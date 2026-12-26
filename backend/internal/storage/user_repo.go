package storage

import (
	"context"
	"database/sql"
	"runtime"
	"strings"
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

// Admin listings never need password hashes or token versions.
const userListQuery = "SELECT id, username, role, status, created_at, updated_at FROM users"
const userListOrder = " ORDER BY created_at, id"

func readUserList(rows *sql.Rows) ([]*model.User, error) {
	defer rows.Close()
	users := make([]*model.User, 0)
	for rows.Next() {
		var u model.User
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.Status, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		users = append(users, &u)
	}
	return users, rows.Err()
}

func (s *DB) GetAllUsers() ([]*model.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(userListQuery + userListOrder)
	if err != nil {
		return nil, err
	}
	return readUserList(rows)
}

type UserPage struct {
	Users    []*model.User  `json:"users"`
	Page     int            `json:"page"`
	PageSize int            `json:"pageSize"`
	Total    int            `json:"total"`
	Counts   map[string]int `json:"counts"`
}

// ListUsersPage reads the role badges, filtered total and page from one snapshot.
func (s *DB) ListUsersPage(ctx context.Context, page, size int, role, query string) (*UserPage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var conditions []string
	var args []any
	if role != "all" && role != "" {
		conditions = append(conditions, "role = ?")
		args = append(args, role)
	}
	if q := strings.TrimSpace(query); q != "" {
		// Match literal underscores and percent signs, including in mixed Chinese/ASCII names.
		conditions = append(conditions, "instr(lower(username), lower(?)) > 0")
		args = append(args, q)
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	var all, admins, regular, total int
	filteredCount := "COUNT(*)"
	if where != "" {
		filteredCount += " FILTER (" + where + ")"
	}
	counts := `SELECT COUNT(*), COUNT(*) FILTER (WHERE role='admin'), COUNT(*) FILTER (WHERE role='user'), ` + filteredCount + " FROM users"
	if err := tx.QueryRowContext(ctx, counts, args...).Scan(&all, &admins, &regular, &total); err != nil {
		return nil, err
	}
	size = max(1, min(100, size))
	page = max(1, min(page, (total+size-1)/size))
	rows, err := tx.QueryContext(ctx, userListQuery+where+userListOrder+" LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, err
	}
	users, err := readUserList(rows)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &UserPage{Users: users, Page: page, PageSize: size, Total: total, Counts: map[string]int{"all": all, "admin": admins, "user": regular}}, nil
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

	err := s.db.QueryRow(`
		SELECT * FROM
			(SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 1) FROM users),
			(`+sourceStatsQuery+`),
			(SELECT COUNT(*), COUNT(*) FILTER (WHERE status IN ('downloading','merging')),
			        COUNT(*) FILTER (WHERE status = 'completed'),
			        COALESCE(SUM(total_bytes) FILTER (WHERE status = 'completed'), 0)
			 FROM download_tasks)
	`).Scan(&stats.TotalUsers, &stats.ActiveUsers, &stats.TotalSources, &stats.EnabledSources,
		&stats.CheckedSources, &stats.OnlineSources, &stats.AverageLatencyMs,
		&stats.TotalTasks, &stats.ActiveTasks, &stats.CompletedTasks, &stats.TotalStorageBytes)
	if err != nil {
		return nil, err
	}

	stats.UptimeSeconds = int64(time.Since(serverStartTime).Seconds())
	stats.Goroutines = runtime.NumGoroutine()

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	stats.MemoryAllocMB = float64(m.Alloc) / (1024 * 1024)

	return &stats, nil
}
