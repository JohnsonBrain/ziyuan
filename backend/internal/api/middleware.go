package api

import (
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"ziyuan-backend/internal/crawler"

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
		addVaryHeader(c.Writer.Header(), "Origin")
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
		case "token", "mt", "ticket", "access_token", "refresh_token":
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
