package storage

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"strings"
	"time"

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

func (s *DB) initSources(jsonPath string) error {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM sources").Scan(&count)
	if err == nil && count > 0 {
		return nil // already populated
	}

	candidates := []string{
		jsonPath,
		"../ziyuanzu-cms-interfaces.json",
		"ziyuanzu-cms-interfaces.json",
	}

	var data []byte
	var readErr error
	for _, p := range candidates {
		if p == "" {
			continue
		}
		data, readErr = os.ReadFile(p)
		if readErr == nil {
			break
		}
	}

	if readErr != nil {
		return fmt.Errorf("could not find json source file: %w", readErr)
	}

	var rawSources []model.RawSource
	if err := json.Unmarshal(data, &rawSources); err != nil {
		return fmt.Errorf("failed to parse json sources: %w", err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO sources (id, name, api_url, api_type, speed, uptime, total_resources, categories, enabled, latency_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, -1)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, item := range rawSources {
		cleanAPI := strings.TrimSpace(item.API)
		if cleanAPI == "" {
			continue
		}
		hash := md5.Sum([]byte(cleanAPI))
		id := hex.EncodeToString(hash[:8])

		catBytes, _ := json.Marshal(item.Categories)
		_, err := stmt.Exec(id, item.Name, cleanAPI, item.APIType, item.Speed, item.Uptime, item.TotalResources, string(catBytes))
		if err != nil {
			slog.Warn("insert source failed", "name", item.Name, "error", err)
		}
	}

	return tx.Commit()
}

func (s *DB) initDefaultSettings() error {
	defaults := map[string]string{
		"downloadDir":        "./downloads",
		"maxConcurrentTasks": "3",
		"maxThreadsPerTask":  "8",
		"enableFFmpeg":       "true",
		"ffmpegPath":         "ffmpeg",
		"allowRegistration":  "true",
		"jwtSecret":          uuid.New().String(),
		"maxDownloadSpeedMB": "0",
	}

	for k, v := range defaults {
		if _, err := s.db.Exec("INSERT OR IGNORE INTO settings (key, value) VALUES (?, ?)", k, v); err != nil {
			slog.Warn("failed to seed default setting", "key", k, "error", err)
		}
	}
	return nil
}

func (s *DB) initDefaultAdmin() error {
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	if err == nil && count > 0 {
		return nil
	}

	// Prefer an operator-supplied password; otherwise generate a strong random one
	// so the account is never seeded with a publicly known default.
	password := strings.TrimSpace(os.Getenv("ADMIN_PASSWORD"))
	generated := false
	if password == "" {
		password, err = generateRandomPassword(16)
		if err != nil {
			return err
		}
		generated = true
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	now := time.Now()
	_, err = s.db.Exec(`
		INSERT OR IGNORE INTO users (id, username, password_hash, role, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?)
	`, uuid.New().String(), "admin", string(hash), "admin", now, now)
	if err == nil {
		if generated {
			slog.Warn("created default administrator 'admin' with a randomly generated password", "password", password)
			slog.Warn("log in and change this password immediately, or set ADMIN_PASSWORD before first start")
		} else {
			slog.Info("created default administrator 'admin' using ADMIN_PASSWORD env")
		}
	}
	return err
}

// generateRandomPassword returns a crypto/rand-backed password drawn from an
// unambiguous alphabet (no 0/O/1/l/I) to make manual transcription easier.
func generateRandomPassword(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	max := big.NewInt(int64(len(alphabet)))
	var b strings.Builder
	b.Grow(n)
	for i := 0; i < n; i++ {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(alphabet[idx.Int64()])
	}
	return b.String(), nil
}

// SanitizeTaskErrorMsg strips HTML tags and truncates raw error logs to 300 characters
