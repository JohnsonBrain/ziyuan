package api

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/crawler"
	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func SetupRouter(db *storage.DB, agg *crawler.Aggregator, mgr *downloader.Manager) *gin.Engine {
	r := gin.New()
	r.Use(RequestLogger(), gin.Recovery(), BodySizeLimit())

	// Do not trust X-Forwarded-For by default: Gin trusts every proxy unless configured,
	// which allowed clients to spoof their IP and bypass login/search rate limiting.
	// Deployments behind a real reverse proxy can opt in via TRUSTED_PROXIES, e.g.
	// TRUSTED_PROXIES=127.0.0.1,172.18.0.0/16
	trustedProxies := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES"))
	switch {
	case trustedProxies == "":
		_ = r.SetTrustedProxies(nil)
	case trustedProxies == "*":
		_ = r.SetTrustedProxies([]string{"0.0.0.0/0", "::/0"})
	default:
		var proxies []string
		for _, part := range strings.Split(trustedProxies, ",") {
			if p := strings.TrimSpace(part); p != "" {
				proxies = append(proxies, p)
			}
		}
		if err := r.SetTrustedProxies(proxies); err != nil {
			_ = r.SetTrustedProxies(nil)
		}
	}
	// Make the effective trust model observable. Behind a reverse proxy with no
	// TRUSTED_PROXIES every request looks like 127.0.0.1, so the login/captcha/search
	// limiters degenerate into one shared bucket for the whole site.
	if trustedProxies == "" {
		slog.Warn("TRUSTED_PROXIES is not set: X-Forwarded-For is ignored and every client appears as the direct peer address; set TRUSTED_PROXIES when behind a reverse proxy or all users share one rate-limit bucket")
	} else {
		slog.Info("trusting X-Forwarded-For from TRUSTED_PROXIES", "proxies", trustedProxies)
	}

	r.Use(CORSMiddleware())
	r.Use(SecurityHeadersMiddleware())
	r.Use(GzipMiddleware())

	settings, _ := db.GetSettings()
	if err := os.MkdirAll(settings.DownloadDir, 0750); err != nil {
		slog.Warn("cannot create download directory", "dir", settings.DownloadDir, "error", err)
	}

	sourceHandler := NewSourceHandler(db, agg)
	searchHandler := NewSearchHandler(agg)
	downloadHandler := NewDownloadHandler(db, mgr)
	settingsHandler := NewSettingsHandler(db, mgr)
	authHandler := NewAuthHandler(db)
	adminHandler := NewAdminHandler(db, mgr)
	historyHandler := NewHistoryHandler(db)

	// Rate limiters for sensitive authentication endpoints, resource-heavy search, and ping storms
	loginLimiter := NewRateLimiter(10, 1*time.Minute)
	registerLimiter := NewRateLimiter(5, 1*time.Minute)
	searchLimiter := NewRateLimiter(30, 1*time.Minute)
	detailLimiter := NewRateLimiter(60, 1*time.Minute)
	sourceTestLimiter := NewRateLimiter(6, 1*time.Minute)
	batchDownloadLimiter := NewRateLimiter(30, 1*time.Minute)
	// SVG captcha rendering is CPU work and the challenge is not consumed until login;
	// without a limit a single client could request it in a tight loop.
	captchaLimiter := NewRateLimiter(30, 1*time.Minute)

	// Stream and download media files with authentication and user isolation
	r.GET("/downloads/*filepath", downloadHandler.ServeFile)
	r.HEAD("/downloads/*filepath", downloadHandler.ServeFile)

	apiGroup := r.Group("/api")
	{
		// Auth routes
		authGroup := apiGroup.Group("/auth")
		{
			authGroup.GET("/captcha", captchaLimiter.Middleware(), authHandler.Captcha)
			authGroup.POST("/register", registerLimiter.Middleware(), authHandler.Register)
			authGroup.POST("/login", loginLimiter.Middleware(), authHandler.Login)
			authGroup.GET("/me", auth.RequireAuth(db, ""), authHandler.GetCurrentUser)
			authGroup.PUT("/password", auth.RequireAuth(db, ""), authHandler.ChangePassword)
		}

		// Admin Management routes
		adminGroup := apiGroup.Group("/admin")
		adminGroup.Use(auth.RequireAuth(db, model.RoleAdmin))
		{
			adminGroup.GET("/stats", adminHandler.GetStats)
			adminGroup.GET("/health", adminHandler.GetSystemHealth)
			adminGroup.GET("/backup", adminHandler.BackupDatabase)
			adminGroup.GET("/users", adminHandler.GetUsers)
			adminGroup.POST("/users", adminHandler.CreateUser)
			adminGroup.PUT("/users/:id/status", adminHandler.UpdateUserStatus)
			adminGroup.PUT("/users/:id/role", adminHandler.UpdateUserRole)
			adminGroup.PUT("/users/:id/reset-password", adminHandler.ResetUserPassword)
			adminGroup.DELETE("/users/:id", adminHandler.DeleteUser)
		}

		// Sources (Admin only)
		sourcesGroup := apiGroup.Group("/sources")
		sourcesGroup.Use(auth.RequireAuth(db, model.RoleAdmin))
		{
			sourcesGroup.GET("", sourceHandler.GetSources)
			sourcesGroup.GET("/", sourceHandler.GetSources)
			sourcesGroup.PUT("/batch-toggle", sourceHandler.BatchToggleSources)
			sourcesGroup.POST("/batch-toggle", sourceHandler.BatchToggleSources)
			sourcesGroup.PUT("/:id/toggle", sourceHandler.ToggleSource)
			sourcesGroup.POST("/:id/toggle", sourceHandler.ToggleSource)
			sourcesGroup.POST("/test", sourceTestLimiter.Middleware(), sourceHandler.TestSources)
			sourcesGroup.POST("/:id/test", sourceTestLimiter.Middleware(), sourceHandler.TestSource)
			sourcesGroup.GET("/export", sourceHandler.ExportSources)
			sourcesGroup.POST("/import", sourceHandler.ImportSources)
			sourcesGroup.DELETE("/:id", sourceHandler.DeleteSource)
			sourcesGroup.POST("/batch-delete", sourceHandler.BatchDeleteSources)
			sourcesGroup.POST("/disable-offline", sourceHandler.DisableOfflineSources)
			sourcesGroup.POST("", sourceHandler.AddSource)
			sourcesGroup.POST("/", sourceHandler.AddSource)
		}

		// Search & Detail are intentionally public to allow anonymous browsing;
		// abuse is bounded by the per-IP rate limiters.
		apiGroup.GET("/search", searchLimiter.Middleware(), searchHandler.Search)
		apiGroup.GET("/search/stream", searchLimiter.Middleware(), searchHandler.SearchStream)
		apiGroup.GET("/detail", detailLimiter.Middleware(), searchHandler.Detail)

		// Downloads (Requires authenticated user)
		downloadGroup := apiGroup.Group("/download")
		downloadGroup.Use(auth.RequireAuth(db, ""))
		{
			downloadGroup.GET("/disk-space", downloadHandler.GetDiskSpace)
			downloadGroup.POST("/tasks", batchDownloadLimiter.Middleware(), downloadHandler.CreateTasks)
			downloadGroup.GET("/tasks", downloadHandler.GetTasks)
			downloadGroup.GET("/playlist", downloadHandler.GetPlaylist)
			downloadGroup.GET("/tasks/:id", downloadHandler.GetTask)
			downloadGroup.POST("/tasks/batch-action", downloadHandler.BatchAction)
			downloadGroup.POST("/tasks/:id/pause", downloadHandler.PauseTask)
			downloadGroup.POST("/tasks/:id/resume", downloadHandler.ResumeTask)
			downloadGroup.POST("/tasks/:id/retry", downloadHandler.RetryTask)
			downloadGroup.POST("/tasks/:id/switch-source", downloadHandler.SwitchSource)
			downloadGroup.POST("/tasks/:id/top", downloadHandler.TopTask)
			downloadGroup.DELETE("/tasks/:id", downloadHandler.DeleteTask)
			downloadGroup.GET("/media-token", downloadHandler.MediaToken)
			downloadGroup.POST("/events-ticket", downloadHandler.IssueEventTicket)
			downloadGroup.POST("/merge-episodes", downloadHandler.MergeEpisodes)
			downloadGroup.POST("/open-folder", downloadHandler.OpenFolder)
		}
		// SSE stream connects with a single-use, 60s event ticket issued by
		// /api/download/events-ticket, so the long-lived JWT never appears in a URL
		// (and therefore never in proxy access logs).
		apiGroup.GET("/download/events", downloadHandler.StreamEvents)

		// Watch History (Requires authenticated user)
		historyGroup := apiGroup.Group("/history")
		historyGroup.Use(auth.RequireAuth(db, ""))
		{
			historyGroup.GET("", historyHandler.GetHistory)
			historyGroup.GET("/item", historyHandler.GetVideoHistory)
			historyGroup.POST("", historyHandler.SaveHistory)
			historyGroup.DELETE("/:id", historyHandler.DeleteHistory)
			historyGroup.DELETE("", historyHandler.ClearHistory)
		}

		// Settings & System (Admin only)
		settingsGroup := apiGroup.Group("/settings")
		settingsGroup.Use(auth.RequireAuth(db, model.RoleAdmin))
		{
			settingsGroup.GET("", settingsHandler.GetSettings)
			settingsGroup.GET("/", settingsHandler.GetSettings)
			settingsGroup.PUT("", settingsHandler.UpdateSettings)
			settingsGroup.PUT("/", settingsHandler.UpdateSettings)
			settingsGroup.PATCH("", settingsHandler.UpdateSettings)
			settingsGroup.PATCH("/", settingsHandler.UpdateSettings)
			settingsGroup.POST("/test-ffmpeg", settingsHandler.TestFFmpeg)
			settingsGroup.POST("/test-dir", settingsHandler.TestDirectory)
		}
		apiGroup.GET("/system/info", auth.RequireAuth(db, model.RoleAdmin), settingsHandler.SystemInfo)
		apiGroup.GET("/system/temp-stats", auth.RequireAuth(db, model.RoleAdmin), settingsHandler.TempStats)
		apiGroup.POST("/system/clean-temp", auth.RequireAuth(db, model.RoleAdmin), settingsHandler.CleanTemp)
		apiGroup.POST("/system/vacuum", auth.RequireAuth(db, model.RoleAdmin), settingsHandler.VacuumDB)
	}

	// Health check
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Serve Frontend SPA if built
	distCandidates := []string{
		"../frontend/dist",
		"frontend/dist",
		"./dist",
	}
	distFound := false
	for _, distPath := range distCandidates {
		if fi, err := os.Stat(distPath); err == nil && fi.IsDir() {
			distFound = true
			// Assets group for content-hashed bundles
			assetsGroup := r.Group("/assets")
			absAssetsDir, absErr := filepath.Abs(filepath.Join(distPath, "assets"))
			assetsPrefix := filepath.ToSlash(absAssetsDir)
			if !strings.HasSuffix(assetsPrefix, "/") {
				assetsPrefix += "/"
			}
			serveAsset := func(c *gin.Context) {
				relPath := strings.TrimPrefix(c.Param("filepath"), "/")
				cleanRel := filepath.Clean(relPath)
				if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") || strings.Contains(cleanRel, ":") {
					c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
					c.JSON(http.StatusForbidden, gin.H{
						"code":    403,
						"message": "Access forbidden",
					})
					return
				}
				filePath := filepath.Join(distPath, "assets", cleanRel)
				absFile, err := filepath.Abs(filePath)
				if err != nil || absErr != nil || (!strings.HasPrefix(filepath.ToSlash(absFile)+"/", assetsPrefix) && filepath.ToSlash(absFile) != strings.TrimSuffix(assetsPrefix, "/")) {
					c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
					c.JSON(http.StatusForbidden, gin.H{
						"code":    403,
						"message": "Access forbidden",
					})
					return
				}
				if fi, err := os.Stat(filePath); err == nil && !fi.IsDir() {
					c.Header("Cache-Control", "public, max-age=31536000, immutable")
					c.File(filePath)
					return
				}
				c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
				c.JSON(http.StatusNotFound, gin.H{
					"code":    404,
					"message": "Asset file not found",
				})
			}
			assetsGroup.GET("/*filepath", serveAsset)
			assetsGroup.HEAD("/*filepath", serveAsset)

			r.NoRoute(func(c *gin.Context) {
				if c.Request.URL.Path == "/api" || strings.HasPrefix(c.Request.URL.Path, "/api/") || c.Request.URL.Path == "/downloads" || strings.HasPrefix(c.Request.URL.Path, "/downloads/") {
					c.JSON(http.StatusNotFound, gin.H{
						"code":    404,
						"message": "Resource or API endpoint not found",
					})
					return
				}
				cleanPath := strings.TrimLeft(filepath.Clean(c.Request.URL.Path), "/\\")
				if cleanPath != "" && cleanPath != "." {
					staticCandidate := filepath.Join(distPath, cleanPath)
					absDist, err1 := filepath.Abs(distPath)
					absCandidate, err2 := filepath.Abs(staticCandidate)
					distPrefix := filepath.ToSlash(absDist)
					if !strings.HasSuffix(distPrefix, "/") {
						distPrefix += "/"
					}
					if err1 == nil && err2 == nil && strings.HasPrefix(filepath.ToSlash(absCandidate)+"/", distPrefix) {
						if sfi, err := os.Stat(staticCandidate); err == nil && !sfi.IsDir() {
							// 7-day cache for root-level static assets (favicon, SVG, webfonts, images)
							ext := strings.ToLower(filepath.Ext(cleanPath))
							if ext == ".ico" || ext == ".svg" || ext == ".png" || ext == ".jpg" || ext == ".webp" || ext == ".woff2" {
								c.Header("Cache-Control", "public, max-age=604800")
							}
							c.File(staticCandidate)
							return
						}
					}
				}
				// SPA index.html: prevent browser caching of HTML entry to ensure instantaneous frontend update delivery
				c.Header("Cache-Control", "no-cache, no-store, must-revalidate")
				c.Header("Pragma", "no-cache")
				c.Header("Expires", "0")
				c.File(filepath.Join(distPath, "index.html"))
			})
			break
		}
	}

	if !distFound {
		r.NoRoute(func(c *gin.Context) {
			if c.Request.URL.Path == "/api" || strings.HasPrefix(c.Request.URL.Path, "/api/") || c.Request.URL.Path == "/downloads" || strings.HasPrefix(c.Request.URL.Path, "/downloads/") {
				c.JSON(http.StatusNotFound, gin.H{
					"code":    404,
					"message": "Resource or API endpoint not found",
				})
				return
			}
			c.JSON(http.StatusNotFound, gin.H{
				"code":    404,
				"message": "Frontend build not found and endpoint not found",
			})
		})
	}

	return r
}
