package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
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
		defer f.Close()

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
				// Do not overwrite existing environment variables set by host/container environment
				if os.Getenv(key) == "" {
					_ = os.Setenv(key, val)
				}
			}
		}
		log.Printf("[Main] Loaded environment configurations from %s", p)
		break
	}
}

func main() {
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
		log.Fatalf("[Main] Failed to initialize SQLite: %v", err)
	}
	defer db.Close()
	log.Println("[Main] Database initialized successfully.")

	// Check and auto-detect optimal FFmpeg (built-in binary, FFMPEG_PATH, or system PATH)
	settings, err := db.GetSettings()
	if err == nil {
		resolvedFFmpeg := downloader.ResolveFFmpegPath(settings.FFmpegPath)
		if resolvedFFmpeg != "" {
			log.Printf("[Main] Detected available FFmpeg at: %s", resolvedFFmpeg)
			settings.FFmpegPath = resolvedFFmpeg
			_ = db.SaveSettings(settings)
		} else {
			log.Println("[Main] Warning: FFmpeg not detected. Video merging will fall back to direct TS concat.")
		}
	}

	aggregator := crawler.NewAggregator(db)
	manager := downloader.NewManager(db)

	// Daily automated maintenance: SQLite snapshot backup rotation and orphaned temp chunks GC
	go startDailyMaintenance(db, manager)

	// Periodically test CMS source latency in background and update database rankings
	go startPeriodicSourceHealthCheck(aggregator)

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
		log.Printf("[Main] Server starting on http://localhost:%s\n", port)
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
		log.Printf("[Main] Server error: %v", err)
	}

	log.Println("[Main] Shutting down server gracefully...")

	// 1. Shutdown HTTP server first to reject new requests and drain in-flight handlers
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("[Main] Server forced to shutdown: %v", err)
	} else {
		log.Println("[Main] HTTP server stopped accepting connections.")
	}

	// 2. Pause active download tasks cleanly and persist state
	manager.Shutdown()
	log.Println("[Main] All active download tasks paused and saved.")

	log.Println("[Main] Server exited cleanly.")
}

func startDailyMaintenance(db *storage.DB, mgr *downloader.Manager) {
	ticker := time.NewTicker(24 * time.Hour)
	// Initial maintenance check 1 minute after startup
	time.AfterFunc(1*time.Minute, func() {
		performDailyMaintenance(db, mgr)
	})

	for range ticker.C {
		performDailyMaintenance(db, mgr)
	}
}

func performDailyMaintenance(db *storage.DB, mgr *downloader.Manager) {
	// 1. Auto backup SQLite DB
	performAutoBackup(db)

	// 2. Auto-recycle orphaned temporary segment directories to keep disk lean
	if mgr != nil {
		cleaned, _, freedFormat, err := mgr.CleanTempDirs(false)
		if err == nil && cleaned > 0 {
			log.Printf("[AutoGC] Automatically cleaned %d orphaned temp directories, freed %s.", cleaned, freedFormat)
		}
	}

	// 3. Clean stale watch history (>90 days) and vacuum SQLite database
	if db != nil {
		deleted, err := db.CleanOldWatchHistory(90)
		if err != nil {
			log.Printf("[AutoGC] Warning: watch history cleanup failed: %v", err)
		} else if deleted > 0 {
			log.Printf("[AutoGC] Cleaned %d expired watch history records (>90 days).", deleted)
		}
		vacRes, err := db.VacuumDB()
		if err != nil {
			// A busy database makes VACUUM fail; staying silent hid a maintenance step
			// that could otherwise be broken for weeks without anyone noticing.
			log.Printf("[AutoGC] Warning: DB vacuum failed (will retry next cycle): %v", err)
		} else if vacRes.FreedBytes > 0 {
			log.Printf("[AutoGC] Routine DB vacuum freed %s (database shrunk from %s to %s).", vacRes.FreedFormat, vacRes.SizeBeforeFormat, vacRes.SizeAfterFormat)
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
		log.Printf("[AutoBackup] Warning: cannot create backup dir: %v", err)
		return
	}

	today := time.Now().Format("20060102")
	todayFile := filepath.Join(backupDir, fmt.Sprintf("ziyuan-auto-%s.db", today))
	if _, err := os.Stat(todayFile); err == nil {
		return // Already backed up today
	}

	if err := db.BackupTo(todayFile); err == nil {
		_ = os.Chmod(todayFile, 0600)
		log.Printf("[AutoBackup] Created daily snapshot: %s", todayFile)
	} else {
		log.Printf("[AutoBackup] Warning: snapshot failed: %v", err)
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
				log.Printf("[AutoBackup] Rotated out old snapshot: %s", old)
			}
		}
	}
}

func startPeriodicSourceHealthCheck(agg *crawler.Aggregator) {
	// Initial health check 30 seconds after server startup
	time.AfterFunc(30*time.Second, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		log.Println("[HealthCheck] Running initial background ping for CMS sources...")
		results := agg.TestAllSources(ctx)
		log.Printf("[HealthCheck] Initial ping completed for %d sources.", len(results))
	})

	// Recurring ping every 12 hours
	ticker := time.NewTicker(12 * time.Hour)
	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		log.Println("[HealthCheck] Running scheduled 12-hour background ping for CMS sources...")
		results := agg.TestAllSources(ctx)
		cancel()
		log.Printf("[HealthCheck] Scheduled ping completed for %d sources.", len(results))
	}
}
