package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"

	"github.com/gin-gonic/gin"
)

// extractTokenFromRequest reads a session JWT only from the Authorization header.
// It deliberately ignores ?token= in the query: the long-lived session JWT must never
// travel in a URL (browser history, proxy logs). Media requests use a short-lived ?mt=
// media token instead, handled separately by ServeFile.
func extractTokenFromRequest(c *gin.Context) string {
	authHeader := c.GetHeader("Authorization")
	if authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
		return strings.TrimSpace(authHeader)
	}
	return ""
}

type BatchCreateTaskReq struct {
	Title            string          `json:"title"`
	SourceName       string          `json:"sourceName"`
	Episodes         []model.Episode `json:"episodes"`
	AutoMerge        bool            `json:"autoMerge"`
	AutoMergeBatchID string          `json:"autoMergeBatchId,omitempty"`
	MoreEpisodes     bool            `json:"moreEpisodes,omitempty"`
}

func (h *DownloadHandler) StreamEvents(c *gin.Context) {
	userID, tokenVersion, ok := consumeSSETicket(strings.TrimSpace(c.Query("ticket")))
	if !ok {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "事件订阅凭据无效或已过期，请重新连接"})
		return
	}

	disconnectChan, unregister := auth.RegisterUserSession(userID)
	defer unregister()
	user, err := h.db.GetUserByID(userID)
	if err != nil || user == nil || user.Status == 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "用户不存在或已被禁用"})
		return
	}
	if tokenVersion != user.TokenVersion {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "登录凭据已失效，请重新登录"})
		return
	}

	if !h.acquireSSESlot(user.ID) {
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"code": 429, "message": "并发实时连接数已达上限，请关闭多余页面后重试"})
		return
	}
	defer h.releaseSSESlot(user.ID)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache, no-transform")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	eventChan := h.manager.SubscribeEvents()
	defer h.manager.UnsubscribeEvents(eventChan)

	// Establish the stream immediately, including when the queue is idle.
	c.Writer.Flush()

	notify := c.Request.Context().Done()
	heartbeatTicker := time.NewTicker(25 * time.Second)
	defer heartbeatTicker.Stop()

	c.Stream(func(w io.Writer) bool {
		select {
		case <-notify:
			return false
		case <-disconnectChan:
			slog.Info("disconnected active SSE session", "username", user.Username, "user_id", user.ID)
			return false
		case <-heartbeatTicker.C:
			// Send lightweight SSE comment ping to keep proxy/firewall connections alive
			_, err := w.Write([]byte(": ping\n\n"))
			return err == nil
		case event, ok := <-eventChan:
			if !ok {
				return false
			}
			// User isolation: regular users only receive their own task events
			if user.Role != model.RoleAdmin && event.UserID != user.ID {
				return true
			}
			bytes, err := json.Marshal(event)
			if err == nil {
				c.SSEvent("download_progress", string(bytes))
			}
			return true
		}
	})
}

// isMediaFilePath reports whether the extension is one this server is willing to stream.
func isMediaFilePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ts", ".mp4", ".m4v", ".mkv", ".webm", ".mov", ".avi", ".flv", ".m3u8":
		return true
	}
	return false
}

// MediaToken issues a short-lived, media-only credential for the current user.
// <video> and hls.js cannot send an Authorization header, so media URLs carry this
// token instead of the long-lived session JWT.
func (h *DownloadHandler) MediaToken(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	settings, err := h.db.GetSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "读取系统设置失败"})
		return
	}
	secret := auth.ResolveSecret(settings.JWTSecret)

	ttl := auth.DefaultMediaTokenTTL
	token, err := auth.GenerateMediaToken(currentUser.ID, currentUser.TokenVersion, secret, ttl)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "签发媒体访问凭据失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data": gin.H{
			"token":     token,
			"expiresIn": int(ttl.Seconds()),
			"expiresAt": time.Now().Add(ttl).Unix(),
		},
	})
}

// ServeFile serves downloaded media files with authentication, range request streaming, and user isolation
func (h *DownloadHandler) ServeFile(c *gin.Context) {
	settings, err := h.db.GetSettings()
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "服务器内部错误"})
		return
	}

	relPath := c.Param("filepath")
	relPath = strings.TrimPrefix(relPath, "/")
	cleanRel := filepath.Clean(relPath)
	if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") || strings.Contains(cleanRel, ":") {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "非法的文件路径"})
		return
	}

	// Security guard: forbid access to actively writing .part files or .temp directories
	slashRel := filepath.ToSlash(cleanRel)
	if strings.HasSuffix(slashRel, ".part") || strings.HasPrefix(slashRel, ".temp/") || strings.Contains(slashRel, "/.temp/") {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "禁止直接访问未就绪的临时分片或 .part 文件"})
		return
	}

	fullPath := filepath.Join(settings.DownloadDir, cleanRel)
	absBase, errBase := filepath.Abs(settings.DownloadDir)
	absFull, errFull := filepath.Abs(fullPath)
	if errBase != nil || errFull != nil || !strings.HasPrefix(filepath.ToSlash(absFull)+"/", filepath.ToSlash(absBase)+"/") && filepath.ToSlash(absFull) != filepath.ToSlash(absBase) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "非法的文件路径"})
		return
	}

	secret := auth.ResolveSecret(settings.JWTSecret)

	// Media URLs may carry a short-lived media token (?mt=) instead of the session JWT.
	// The browser cannot attach an Authorization header to <video>/hls.js requests, so
	// this is what the player uses; a leaked URL therefore cannot be replayed as a login.
	var claims *model.JWTClaims
	if mediaToken := strings.TrimSpace(c.Query("mt")); mediaToken != "" {
		if mc, mtErr := auth.ParseMediaToken(mediaToken, secret); mtErr == nil {
			claims = &model.JWTClaims{UserID: mc.UserID, Exp: mc.Exp, Ver: mc.Ver}
		}
	}
	if claims == nil {
		token := extractTokenFromRequest(c)
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请登录后访问媒体资源"})
			return
		}
		parsedClaims, parseErr := auth.ParseToken(token, secret)
		if parseErr != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "登录凭据已失效"})
			return
		}
		claims = parsedClaims
	}

	user, err := auth.GetCachedUser(h.db, claims.UserID)
	if err != nil || user == nil || user.Status == 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "用户状态异常"})
		return
	}
	if claims.Ver != user.TokenVersion {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "登录凭据已失效，请重新登录"})
		return
	}

	// Permission verification: admin can access all, regular users can only access their own
	if user.Role != model.RoleAdmin {
		slashPath := filepath.ToSlash(cleanRel)
		parts := strings.Split(slashPath, "/")
		allowed := false
		if len(parts) > 0 && parts[0] == user.Username {
			allowed = true
		} else {
			owned, err := h.db.IsTaskFileOwnedByUser(cleanRel, user.ID)
			if err == nil && owned {
				allowed = true
			}
		}

		if !allowed {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "无权访问此下载文件"})
			return
		}
	}

	fi, err := os.Stat(fullPath)
	if err != nil || fi.IsDir() {
		// The download root may have been changed after this file was written. Resolve
		// the task's persisted relative path and serve the absolute file path recorded
		// on the task, so already completed videos keep playing after a root change.
		lookupUserID := ""
		if user.Role != model.RoleAdmin {
			lookupUserID = user.ID
		}
		if stored, lookupErr := h.db.FindTaskByStoredRelativePath(cleanRel, lookupUserID); lookupErr == nil && stored != nil {
			if recordedPath := strings.TrimSpace(stored.FilePath); recordedPath != "" && isMediaFilePath(recordedPath) {
				if recordedInfo, statErr := os.Stat(recordedPath); statErr == nil && !recordedInfo.IsDir() {
					fullPath = recordedPath
					fi = recordedInfo
					err = nil
				}
			}
		}
		if err != nil || fi.IsDir() {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"code": 404, "message": "文件不存在或尚未下载完成"})
			return
		}
	}

	// Explicit MIME types and streaming headers for media files
	ext := strings.ToLower(filepath.Ext(fullPath))
	switch ext {
	case ".ts":
		c.Header("Content-Type", "video/mp2t")
	case ".mp4", ".m4v":
		c.Header("Content-Type", "video/mp4")
	case ".mkv":
		c.Header("Content-Type", "video/x-matroska")
	case ".webm":
		c.Header("Content-Type", "video/webm")
	case ".mov":
		c.Header("Content-Type", "video/quicktime")
	case ".avi":
		c.Header("Content-Type", "video/x-msvideo")
	case ".flv":
		c.Header("Content-Type", "video/x-flv")
	case ".m3u8":
		c.Header("Content-Type", "application/vnd.apple.mpegurl")
	}
	c.Header("Accept-Ranges", "bytes")
	c.Header("Cache-Control", "private, max-age=3600")

	// Support direct attachment file download to local device
	if c.Query("download") == "1" || c.Query("attachment") == "1" {
		fileName := filepath.Base(fullPath)
		safeASCII := strings.ReplaceAll(fileName, `"`, "")
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, safeASCII, url.PathEscape(fileName)))
	}

	// Serve content with HTTP 206 Range support natively
	http.ServeFile(c.Writer, c.Request, fullPath)
}
