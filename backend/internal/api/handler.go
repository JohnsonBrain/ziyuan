package api

import (
	"log/slog"
	"net"
	"net/http"
	"net/url"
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
	"github.com/google/uuid"
)

// isAllowedOrigin determines whether a client Origin is trusted for credentialed access
func isAllowedOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	// Allow localhost / loopback on any port
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	// Allow private LAN IPs (e.g. 192.168.x.x, 10.x.x.x, 172.16-31.x.x) for NAS/home deployments
	if ip := net.ParseIP(host); ip != nil {
		if crawler.IsPrivateIP(ip) {
			return true
		}
	}
	// Allow custom origins from environment
	if custom := os.Getenv("ALLOWED_ORIGINS"); custom != "" {
		if custom == "*" {
			return true
		}
		for _, o := range strings.Split(custom, ",") {
			trimmed := strings.TrimSpace(o)
			if trimmed == origin || trimmed == host {
				return true
			}
		}
	}
	return false
}

func CORSMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.Request.Header.Get("Origin")
		if origin != "" {
			if isAllowedOrigin(origin) {
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			// For any other origin no Access-Control-Allow-Origin header is emitted, so the
			// browser blocks the cross-origin read. Replying "*" here advertised this API
			// to every site on the internet even though it is not meant to be public CORS.
		} else {
			c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		}
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, accept, origin, Cache-Control, X-Requested-With")
		c.Writer.Header().Set("Access-Control-Expose-Headers", "X-Refresh-Token, Content-Disposition, Content-Length")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE, PATCH")
		c.Writer.Header().Set("Access-Control-Max-Age", "86400")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}

		c.Next()
	}
}

// The SPA bundle served by this process must be allowed to load its own scripts,
// styles and media, while JSON API responses get a policy that permits nothing.
const (
	apiCSP = "default-src 'none'; frame-ancestors 'self'; base-uri 'self'; form-action 'self'"
	spaCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src * data: blob:; media-src * blob: data:; font-src 'self' data:; " +
		"connect-src * ws: wss:; worker-src 'self' blob:; frame-ancestors 'self'; " +
		"base-uri 'self'; object-src 'none'; form-action 'self'"
)

func SecurityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Set("X-Content-Type-Options", "nosniff")
		c.Writer.Header().Set("X-Frame-Options", "SAMEORIGIN")
		c.Writer.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Writer.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// Content-Security-Policy: block inline/third-party scripts everywhere. Media and
		// file responses are skipped because a share link opened directly is a media
		// document the browser renders itself, not a page we control.
		path := c.Request.URL.Path
		switch {
		case path == "/health" || path == "/api" || strings.HasPrefix(path, "/api/"):
			c.Writer.Header().Set("Content-Security-Policy", apiCSP)
		case strings.HasPrefix(path, "/downloads"):
			// Media/file responses: no document policy applies.
		default:
			c.Writer.Header().Set("Content-Security-Policy", spaCSP)
		}
		c.Next()
	}
}

// redactedQuery strips credentials from the query string before it is written to the
// access log. Media playback and SSE authenticate through the URL, and the previous
// gin.Default logger persisted those tokens verbatim on every request.
func redactedQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "redacted"
	}
	changed := false
	for key := range values {
		switch strings.ToLower(key) {
		case "token", "mt", "access_token", "refresh_token":
			values.Set(key, "***")
			changed = true
		}
	}
	if !changed {
		return rawQuery
	}
	return values.Encode()
}

// requestIDHeader is echoed back to clients and included in structured logs so a single
// request can be correlated across the access log and any internal error it triggered.
const (
	requestIDHeader = "X-Request-Id"
	ctxRequestIDKey = "request_id"
)

// RequestLogger logs method, path and status with credentials removed from the query,
// assigning (or propagating) a request id and emitting a structured log line.
func RequestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		if q := redactedQuery(c.Request.URL.RawQuery); q != "" {
			path = path + "?" + q
		}

		id := strings.TrimSpace(c.GetHeader(requestIDHeader))
		if id == "" {
			id = uuid.New().String()
		}
		if len(id) > 128 {
			id = id[:128]
		}
		// Set the header before the handler writes the response, otherwise it is dropped.
		c.Set(ctxRequestIDKey, id)
		c.Writer.Header().Set(requestIDHeader, id)

		c.Next()

		slog.Info("http request",
			"request_id", id,
			"method", c.Request.Method,
			"path", path,
			"status", c.Writer.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
			"client_ip", c.ClientIP(),
		)
	}
}

// internalError logs the real cause and answers with a generic message, so SQLite
// errors, column names and local filesystem paths never reach the client.
func internalError(c *gin.Context, action string, err error) {
	rid, _ := c.Get(ctxRequestIDKey)
	slog.Error("request failed",
		"request_id", rid,
		"method", c.Request.Method,
		"path", c.Request.URL.Path,
		"action", action,
		"error", err,
	)
	c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": action + "失败，请稍后重试"})
}

// API requests carry small JSON documents, so the body is capped before it is decoded.
// Without this an unauthenticated POST to /api/auth/login or /api/auth/register could
// make the process buffer an arbitrarily large payload.
const (
	defaultMaxBodyBytes = 8 << 20  // 8 MiB for regular API calls
	importMaxBodyBytes  = 32 << 20 // importing a full source list is legitimately larger
)

// BodySizeLimit rejects oversized request bodies while they are being read instead of
// letting handlers buffer them into memory.
func BodySizeLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := int64(defaultMaxBodyBytes)
		if c.Request.URL.Path == "/api/sources/import" {
			limit = importMaxBodyBytes
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}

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
