package storage

import (
	"fmt"
	"log/slog"
	"strings"

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
)

// Settings operations

// fallbackJWTSecret is used only when the settings table cannot be read. It is random
// per process so a transient DATABASE error can never degrade token signing to a
// publicly known constant.
var fallbackJWTSecret = uuid.New().String()

func (s *DB) getSettingsFromDB() (model.Settings, error) {
	settings := model.Settings{
		DownloadDir:        "./downloads",
		MaxConcurrentTasks: 3,
		MaxThreadsPerTask:  8,
		EnableFFmpeg:       true,
		FFmpegPath:         "ffmpeg",
		AllowRegistration:  true,
		JWTSecret:          fallbackJWTSecret,
	}

	rows, err := s.db.Query("SELECT key, value FROM settings")
	if err != nil {
		return settings, err
	}
	defer rows.Close()

	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return settings, err
		}
		switch k {
		case "downloadDir":
			settings.DownloadDir = v
		case "maxConcurrentTasks":
			var val int
			fmt.Sscanf(v, "%d", &val)
			if val > 0 {
				settings.MaxConcurrentTasks = val
			}
		case "maxThreadsPerTask":
			var val int
			fmt.Sscanf(v, "%d", &val)
			if val > 0 {
				settings.MaxThreadsPerTask = val
			}
		case "enableFFmpeg":
			settings.EnableFFmpeg = v == "true" || v == "1"
		case "ffmpegPath":
			settings.FFmpegPath = v
		case "allowRegistration":
			settings.AllowRegistration = v == "true" || v == "1"
		case "jwtSecret":
			if strings.TrimSpace(v) != "" {
				settings.JWTSecret = strings.TrimSpace(v)
			}
		case "minFreeDiskGB":
			var val int
			fmt.Sscanf(v, "%d", &val)
			if val > 0 {
				settings.MinFreeDiskGB = val
			}
		case "maxDownloadSpeedMB":
			var val float64
			fmt.Sscanf(v, "%f", &val)
			if val >= 0 {
				settings.MaxDownloadSpeedMB = val
			}
		}
	}
	if err := rows.Err(); err != nil {
		return settings, err
	}
	if settings.MinFreeDiskGB <= 0 {
		settings.MinFreeDiskGB = 1
	}
	return settings, nil
}

func (s *DB) getSettingsNoLock() model.Settings {
	settings, _ := s.GetSettings()
	return settings
}

func (s *DB) GetSettings() (model.Settings, error) {
	s.settingsMu.RLock()
	if s.cachedSettings != nil {
		defer s.settingsMu.RUnlock()
		return *s.cachedSettings, nil
	}
	s.settingsMu.RUnlock()

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.cachedSettings != nil {
		return *s.cachedSettings, nil
	}
	settings, err := s.getSettingsFromDB()
	if err != nil {
		// Do NOT cache the fallback: a transient SQLITE_BUSY/IO error must not pin
		// defaults (including the fallback JWT secret) for the process lifetime.
		slog.Warn("settings read failed; using uncached fallback", "error", err)
		return settings, err
	}
	s.cachedSettings = &settings
	return settings, nil
}

func (s *DB) SaveSettings(settings model.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	minGB := settings.MinFreeDiskGB
	if minGB <= 0 {
		minGB = 1
	}

	pairs := map[string]string{
		"downloadDir":        settings.DownloadDir,
		"maxConcurrentTasks": fmt.Sprintf("%d", settings.MaxConcurrentTasks),
		"maxThreadsPerTask":  fmt.Sprintf("%d", settings.MaxThreadsPerTask),
		"enableFFmpeg":       fmt.Sprintf("%t", settings.EnableFFmpeg),
		"ffmpegPath":         settings.FFmpegPath,
		"allowRegistration":  fmt.Sprintf("%t", settings.AllowRegistration),
		"jwtSecret":          settings.JWTSecret,
		"minFreeDiskGB":      fmt.Sprintf("%d", minGB),
		"maxDownloadSpeedMB": fmt.Sprintf("%.2f", settings.MaxDownloadSpeedMB),
	}

	stmt, err := tx.Prepare("INSERT OR REPLACE INTO settings (key, value) VALUES (?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for k, v := range pairs {
		if _, err := stmt.Exec(k, v); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	// Invalidate and update in-memory settings cache atomically
	s.settingsMu.Lock()
	s.cachedSettings = &settings
	s.settingsMu.Unlock()

	return nil
}
