package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"ziyuan-backend/internal/api"
	"ziyuan-backend/internal/crawler"
	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/storage"
)

// loadDotEnv loads key-value environment variables from .env files if present
func loadDotEnv(paths ...string) {
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}

		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				key := strings.TrimSpace(parts[0])
				val := strings.TrimSpace(parts[1])
				// Strip surrounding quotes
				if (strings.HasPrefix(val, "\"") && strings.HasSuffix(val, "\"")) ||
					(strings.HasPrefix(val, "'") && strings.HasSuffix(val, "'")) {
					val = val[1 : len(val)-1]
				}
				// Do not overwrite variables already present in the host/container
				// environment. LookupEnv distinguishes "unset" from "set to empty",
				// so an intentionally empty override is respected too.
				if _, exists := os.LookupEnv(key); !exists {
					_ = os.Setenv(key, val)
				}
			}
		}
		_ = f.Close()
		slog.Info("loaded environment configuration", "file", p)
		break
	}
}

// configureLogging sets the process-wide slog logger, honoring LOG_LEVEL
// (debug|info|warn|error) while writing human-readable text to stderr.
func configureLogging() {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}

func main() {
	configureLogging()
	log.Println("==================================================")
	log.Println("  影视资源采集与下载聚合系统 (Ziyuan Aggregator)  ")
	log.Println("==================================================")

	loadDotEnv(".env", "../.env", filepath.Join("data", ".env"))

	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "data"
	}
	dbPath := filepath.Join(dataDir, "ziyuan.db")

	jsonPath := filepath.Join("..", "ziyuanzu-cms-interfaces.json")
	if _, err := os.Stat(jsonPath); os.IsNotExist(err) {
		jsonPath = "ziyuanzu-cms-interfaces.json"
	}

	db, err := storage.InitDB(dbPath, jsonPath)
	if err != nil {
		slog.Error("failed to initialize SQLite", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	slog.Info("database initialized successfully")

	// Check and auto-detect optimal FFmpeg (built-in binary, FFMPEG_PATH, or system PATH)
	settings, err := db.GetSettings()
	if err == nil {
		resolvedFFmpeg := downloader.ResolveFFmpegPath(settings.FFmpegPath)
		if resolvedFFmpeg != "" {
			slog.Info("detected available ffmpeg", "path", resolvedFFmpeg)
			settings.FFmpegPath = resolvedFFmpeg
			if err := db.SaveSettings(settings); err != nil {
				slog.Warn("failed to persist detected ffmpeg path", "error", err)
			}
		} else {
			slog.Warn("ffmpeg not detected; video merging will fall back to direct TS concat")
		}
	}

	aggregator := crawler.NewAggregator(db)
	manager := downloader.NewManager(db)

	bgStop := make(chan struct{})

	// Daily automated maintenance: SQLite snapshot backup rotation and orphaned temp chunks GC
	go startDailyMaintenance(db, manager, bgStop)

	// Periodically test CMS source latency in background and update database rankings
	go startPeriodicSourceHealthCheck(aggregator, bgStop)

	router := api.SetupRouter(db, aggregator, manager)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:    ":" + port,
		Handler: router,
		// ReadHeaderTimeout and IdleTimeout stop half-open or idle connections from
		// pinning a goroutine and a file descriptor forever (Slowloris). WriteTimeout is
		// intentionally left unset: it would cut SSE streams and large Range responses.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	// Run HTTP server in background
	serverErr := make(chan error, 1)
	go func() {
		slog.Info("server starting", "url", "http://localhost:"+port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	// Wait for interrupt signal to gracefully shut down the server
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)

	select {
	case <-quit:
	case err := <-serverErr:
		// Fall through to the normal cleanup instead of log.Fatalf, which would skip
		// the deferred database close and leave active tasks unpersisted.
		slog.Error("server error", "error", err)
	}

	slog.Info("shutting down server gracefully")

	// 1. Shutdown HTTP server first to reject new requests and drain in-flight handlers
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("server forced to shutdown", "error", err)
	} else {
		slog.Info("http server stopped accepting connections")
	}

	// 2. Pause active download tasks cleanly and persist state
	manager.Shutdown()
	close(bgStop)
	slog.Info("all active download tasks paused and saved")

	slog.Info("server exited cleanly")
}

func startDailyMaintenance(db *storage.DB, mgr *downloader.Manager, stop <-chan struct{}) {
	// Initial maintenance check 1 minute after startup
	initial := time.NewTimer(1 * time.Minute)
	select {
	case <-stop:
		initial.Stop()
		return
	case <-initial.C:
		performDailyMaintenance(db, mgr)
	}

	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			performDailyMaintenance(db, mgr)
		}
	}
}

func performDailyMaintenance(db *storage.DB, mgr *downloader.Manager) {
	// 1. Auto backup SQLite DB
	performAutoBackup(db)

	// 2. Auto-recycle orphaned temporary segment directories to keep disk lean
	if mgr != nil {
		cleaned, _, freedFormat, err := mgr.CleanTempDirs(false)
		if err == nil && cleaned > 0 {
			slog.Info("auto-cleaned orphaned temp directories", "dirs", cleaned, "freed", freedFormat)
		}
	}

	// 3. Clean stale watch history (>90 days) and vacuum SQLite database
	if db != nil {
		deleted, err := db.CleanOldWatchHistory(90)
		if err != nil {
			slog.Warn("watch history cleanup failed", "error", err)
		} else if deleted > 0 {
			slog.Info("cleaned expired watch history records", "count", deleted)
		}
		vacRes, err := db.VacuumDB()
		if err != nil {
			// A busy database makes VACUUM fail; staying silent hid a maintenance step
			// that could otherwise be broken for weeks without anyone noticing.
			slog.Warn("db vacuum failed; will retry next cycle", "error", err)
		} else if vacRes.FreedBytes > 0 {
			slog.Info("routine db vacuum completed", "freed", vacRes.FreedFormat, "before", vacRes.SizeBeforeFormat, "after", vacRes.SizeAfterFormat)
		}
	}
}

func performAutoBackup(db *storage.DB) {
	if db == nil {
		return
	}
	backupDir := filepath.Join(filepath.Dir(db.GetDBPath()), "backups")
	// The snapshot contains password hashes and the JWT secret; keep it owner-only.
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		slog.Warn("cannot create backup dir", "error", err)
		return
	}

	today := time.Now().Format("20060102")
	todayFile := filepath.Join(backupDir, fmt.Sprintf("ziyuan-auto-%s.db", today))
	if _, err := os.Stat(todayFile); err == nil {
		return // Already backed up today
	}

	if err := db.BackupTo(todayFile); err == nil {
		if chmodErr := os.Chmod(todayFile, 0600); chmodErr != nil {
			slog.Warn("failed to restrict backup file permissions", "file", todayFile, "error", chmodErr)
		}
		slog.Info("created daily snapshot", "file", todayFile)
	} else {
		slog.Warn("snapshot failed", "error", err)
	}

	// Keep only the most recent 7 backups
	if entries, err := os.ReadDir(backupDir); err == nil {
		var backups []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "ziyuan-auto-") && strings.HasSuffix(e.Name(), ".db") {
				backups = append(backups, filepath.Join(backupDir, e.Name()))
			}
		}
		sort.Strings(backups)
		if len(backups) > 7 {
			for _, old := range backups[:len(backups)-7] {
				_ = os.Remove(old)
				slog.Info("rotated out old snapshot", "file", old)
			}
		}
	}
}

func startPeriodicSourceHealthCheck(agg *crawler.Aggregator, stop <-chan struct{}) {
	// Initial health check 30 seconds after server startup
	initial := time.NewTimer(30 * time.Second)
	select {
	case <-stop:
		initial.Stop()
		return
	case <-initial.C:
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		slog.Info("running initial background ping for CMS sources")
		results := agg.TestAllSources(ctx)
		cancel()
		slog.Info("initial ping completed", "sources", len(results))
	}

	// Recurring ping every 12 hours
	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			slog.Info("running scheduled 12-hour background ping")
			results := agg.TestAllSources(ctx)
			cancel()
			slog.Info("scheduled ping completed", "sources", len(results))
		}
	}
}
