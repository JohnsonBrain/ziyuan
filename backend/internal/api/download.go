package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// Bounds for bulk request payloads, so one call cannot fan out into an unbounded
// number of database statements or files fed to ffmpeg.
const (
	maxMergeEpisodes    = 500
	maxBatchActionTasks = 1000
)

type DownloadHandler struct {
	db      *storage.DB
	manager *downloader.Manager
}

func NewDownloadHandler(db *storage.DB, mgr *downloader.Manager) *DownloadHandler {
	return &DownloadHandler{db: db, manager: mgr}
}

func (h *DownloadHandler) GetDiskSpace(c *gin.Context) {
	settings, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "获取磁盘空间信息", err)
		return
	}

	diskInfo, err := downloader.GetDiskSpace(settings.DownloadDir)
	if err != nil {
		internalError(c, "获取磁盘信息", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data": gin.H{
			"diskSpace":          diskInfo,
			"minFreeDiskGB":      settings.MinFreeDiskGB,
			"downloadDir":        settings.DownloadDir,
			"maxDownloadSpeedMB": settings.MaxDownloadSpeedMB,
		},
	})
}

func extractTokenFromRequest(c *gin.Context) string {
	authHeader := c.GetHeader("Authorization")
	if authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
		return strings.TrimSpace(authHeader)
	}
	return strings.TrimSpace(c.Query("token"))
}

type BatchCreateTaskReq struct {
	Title            string          `json:"title"`
	SourceName       string          `json:"sourceName"`
	Episodes         []model.Episode `json:"episodes"`
	AutoMerge        bool            `json:"autoMerge"`
	AutoMergeBatchID string          `json:"autoMergeBatchId,omitempty"`
}

func (h *DownloadHandler) CreateTasks(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	var req BatchCreateTaskReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
		return
	}

	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "影片标题不能为空"})
		return
	}

	if len(req.Episodes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "no episodes provided"})
		return
	}

	if len(req.Episodes) > 150 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "单次批量添加任务上限为 150 集，请分批提交"})
		return
	}

	var validEpisodes []model.Episode
	for _, ep := range req.Episodes {
		rawURL := strings.TrimSpace(ep.URL)
		if rawURL == "" {
			continue
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			continue
		}
		ep.URL = rawURL
		ep.Name = strings.TrimSpace(ep.Name)
		if ep.Name == "" {
			ep.Name = "正片"
		}
		validEpisodes = append(validEpisodes, ep)
	}

	if len(validEpisodes) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "所选分集没有包含有效的 http/https 播放地址"})
		return
	}
	req.Episodes = validEpisodes

	createdTasks, err := h.manager.CreateTasksBatchWithBatchID(req.Title, req.SourceName, currentUser.ID, currentUser.Username, req.Episodes, req.AutoMerge, req.AutoMergeBatchID)
	if err != nil {
		internalError(c, "创建下载任务", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": fmt.Sprintf("已创建 %d 个下载任务", len(createdTasks)),
		"data":    createdTasks,
	})
}

func (h *DownloadHandler) GetTasks(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	status := strings.TrimSpace(c.Query("status"))
	kw := strings.TrimSpace(c.Query("kw"))
	if kw == "" {
		kw = strings.TrimSpace(c.Query("keyword"))
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "0"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "0"))

	targetUserID := currentUser.ID
	if currentUser.Role == model.RoleAdmin {
		filterUserID := strings.TrimSpace(c.Query("user_id"))
		if filterUserID != "" {
			targetUserID = filterUserID
		} else if c.Query("all_users") == "true" {
			targetUserID = ""
		}
	}

	// Paged query if limit > 0
	if limit > 0 {
		tasks, total, err := h.db.GetTasksFiltered(targetUserID, status, kw, page, limit)
		if err != nil {
			internalError(c, "获取任务列表", err)
			return
		}
		if tasks == nil {
			tasks = []*model.DownloadTask{}
		}
		counts, _ := h.db.GetTaskCounts(targetUserID)
		c.JSON(http.StatusOK, gin.H{
			"code":    200,
			"message": "success",
			"data": gin.H{
				"tasks":  tasks,
				"total":  total,
				"page":   page,
				"limit":  limit,
				"counts": counts,
			},
		})
		return
	}

	// Backward-compatible unpaginated query
	var tasks []*model.DownloadTask
	var err error
	if targetUserID == "" {
		tasks, err = h.db.GetAllTasks()
	} else {
		tasks, err = h.db.GetTasksByUser(targetUserID)
	}

	if err != nil {
		internalError(c, "获取任务列表", err)
		return
	}
	if tasks == nil {
		tasks = []*model.DownloadTask{}
	}

	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "success", "data": tasks})
}

func (h *DownloadHandler) checkTaskOwnership(c *gin.Context, taskID string) (*model.DownloadTask, bool) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return nil, false
	}

	task, err := h.db.GetTaskByID(taskID)
	if err != nil || task == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "任务不存在"})
		return nil, false
	}

	if currentUser.Role != model.RoleAdmin && task.UserID != currentUser.ID {
		c.JSON(http.StatusForbidden, gin.H{"code": 403, "message": "无权操作其他用户的下载任务"})
		return nil, false
	}

	return task, true
}

func (h *DownloadHandler) GetTask(c *gin.Context) {
	id := c.Param("id")
	task, ok := h.checkTaskOwnership(c, id)
	if !ok {
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    task,
	})
}

func (h *DownloadHandler) PauseTask(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.checkTaskOwnership(c, id); !ok {
		return
	}

	if err := h.manager.PauseTask(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "task paused"})
}

func (h *DownloadHandler) ResumeTask(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.checkTaskOwnership(c, id); !ok {
		return
	}

	if err := h.manager.ResumeTask(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "task resumed"})
}

func (h *DownloadHandler) RetryTask(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.checkTaskOwnership(c, id); !ok {
		return
	}

	if err := h.manager.RetryTask(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "task queued for retry"})
}

func (h *DownloadHandler) TopTask(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.checkTaskOwnership(c, id); !ok {
		return
	}

	if err := h.manager.TopTask(id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "任务已成功置顶并优先调度"})
}

type SwitchTaskSourceReq struct {
	SourceName string `json:"sourceName" binding:"required"`
	SourceURL  string `json:"sourceUrl" binding:"required"`
}

func (h *DownloadHandler) SwitchSource(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.checkTaskOwnership(c, id); !ok {
		return
	}

	var req SwitchTaskSourceReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "sourceName and sourceUrl are required"})
		return
	}

	rawURL := strings.TrimSpace(req.SourceURL)
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "必须提供合法的 http/https 播放地址"})
		return
	}

	updated, err := h.manager.SwitchTaskSource(id, req.SourceName, rawURL)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "已成功切换采集源并重新启动调度",
		"data":    updated,
	})
}

func (h *DownloadHandler) DeleteTask(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.checkTaskOwnership(c, id); !ok {
		return
	}

	deleteFile := c.Query("delete_file") == "true"
	if err := h.manager.DeleteTask(id, deleteFile); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "task deleted"})
}

type OpenFolderReq struct {
	TaskID string `json:"taskId"`
}

func (h *DownloadHandler) resolveTaskLocalPath(task *model.DownloadTask) (string, bool, bool) {
	// 1. Direct check on task.FilePath
	if p := strings.TrimSpace(task.FilePath); p != "" {
		if fi, err := os.Stat(p); err == nil {
			abs, _ := filepath.Abs(p)
			return filepath.Clean(abs), fi.IsDir(), true
		}
		// If the file doesn't exist, check if its parent directory exists
		parent := filepath.Dir(p)
		if fi, err := os.Stat(parent); err == nil && fi.IsDir() {
			abs, _ := filepath.Abs(parent)
			return filepath.Clean(abs), true, true
		}
	}

	// 2. Resolve relative to settings.DownloadDir
	if h.db != nil {
		if settings, err := h.db.GetSettings(); err == nil && strings.TrimSpace(settings.DownloadDir) != "" {
			downloadDir := strings.TrimSpace(settings.DownloadDir)

			// Try settings.DownloadDir + task.RelativePath
			if rel := strings.TrimSpace(task.RelativePath); rel != "" {
				cand := filepath.Join(downloadDir, filepath.FromSlash(rel))
				if fi, err := os.Stat(cand); err == nil {
					abs, _ := filepath.Abs(cand)
					return filepath.Clean(abs), fi.IsDir(), true
				}
				candDir := filepath.Dir(cand)
				if fi, err := os.Stat(candDir); err == nil && fi.IsDir() {
					abs, _ := filepath.Abs(candDir)
					return filepath.Clean(abs), true, true
				}
			}

			// Try settings.DownloadDir + sanitize(username) + sanitize(title) + filename
			cleanUser := task.Username
			if cleanUser == "" {
				cleanUser = "default"
			}
			seriesDir := filepath.Join(downloadDir, cleanUser, task.Title)
			if fi, err := os.Stat(seriesDir); err == nil && fi.IsDir() {
				if p := strings.TrimSpace(task.FilePath); p != "" {
					candFile := filepath.Join(seriesDir, filepath.Base(p))
					if fiF, errF := os.Stat(candFile); errF == nil {
						abs, _ := filepath.Abs(candFile)
						return filepath.Clean(abs), fiF.IsDir(), true
					}
				}
				abs, _ := filepath.Abs(seriesDir)
				return filepath.Clean(abs), true, true
			}
		}
	}

	// 3. Check temp directory if still downloading
	if temp := strings.TrimSpace(task.TempDir); temp != "" {
		if fi, err := os.Stat(temp); err == nil && fi.IsDir() {
			abs, _ := filepath.Abs(temp)
			return filepath.Clean(abs), true, true
		}
	}

	return "", false, false
}

// OpenFolder opens the target task file or its folder in the OS native file explorer
func (h *DownloadHandler) OpenFolder(c *gin.Context) {
	var req OpenFolderReq
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.TaskID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "taskId is required"})
		return
	}

	task, ok := h.checkTaskOwnership(c, strings.TrimSpace(req.TaskID))
	if !ok {
		return
	}

	resolvedPath, isDir, found := h.resolveTaskLocalPath(task)
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "本地文件或所在目录尚未生成"})
		return
	}

	cmd := createOpenFolderCmd(resolvedPath, isDir)
	if err := cmd.Start(); err != nil {
		internalError(c, "打开系统文件管理器", err)
		return
	}
	go func() {
		_ = cmd.Wait()
	}()
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "已在系统文件管理器中打开"})
}

type BatchActionReq struct {
	Action     string   `json:"action"`     // "pause" | "resume" | "retry" | "delete"
	TaskIDs    []string `json:"taskIds"`    // optional: specific IDs to operate on
	DeleteFile bool     `json:"deleteFile"` // for delete action: whether to remove physical file
}

func (h *DownloadHandler) BatchAction(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	var req BatchActionReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "action is required"})
		return
	}
	if len(req.TaskIDs) > maxBatchActionTasks {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": fmt.Sprintf("单次最多操作 %d 个任务", maxBatchActionTasks)})
		return
	}

	var allTasks []*model.DownloadTask
	var err error
	// Scope bulk actions to the caller's own tasks by default. Administrators used to
	// silently operate on every user's tasks here while their UI only listed their own
	// tasks (which could pause/retry/delete other users' downloads). Global operations
	// must now be requested explicitly via ?all_users=true, or by passing task IDs.
	if currentUser.Role == model.RoleAdmin && (len(req.TaskIDs) > 0 || c.Query("all_users") == "true") {
		allTasks, err = h.db.GetAllTasks()
	} else {
		allTasks, err = h.db.GetTasksByUser(currentUser.ID)
	}
	if err != nil {
		internalError(c, "获取任务列表", err)
		return
	}

	targetMap := make(map[string]bool)
	for _, id := range req.TaskIDs {
		targetMap[id] = true
	}

	var matchedIDs []string
	for _, t := range allTasks {
		if len(req.TaskIDs) > 0 && !targetMap[t.ID] {
			continue
		}
		if (action == "resume" || action == "retry" || action == "pause") && (t.SourceName == "本地合并" || t.SourceURL == "" || t.Status == model.StatusMerging) {
			continue
		}
		if len(req.TaskIDs) == 0 {
			switch action {
			case "pause":
				if t.Status != model.StatusDownloading && t.Status != model.StatusPending {
					continue
				}
			case "resume":
				if t.Status != model.StatusPaused && t.Status != model.StatusFailed {
					continue
				}
			case "retry":
				if t.Status != model.StatusFailed {
					continue
				}
			case "delete":
				statusFilter := strings.ToLower(strings.TrimSpace(c.Query("status")))
				if statusFilter != "" {
					if string(t.Status) != statusFilter {
						continue
					}
				} else if t.Status == model.StatusDownloading || t.Status == model.StatusMerging {
					// When deleting without IDs and without a specific status filter, protect active downloads
					continue
				}
			}
		}
		matchedIDs = append(matchedIDs, t.ID)
	}

	var affected int
	switch action {
	case "pause":
		affected = h.manager.BatchPause(matchedIDs)
	case "resume", "retry":
		affected = h.manager.BatchResume(matchedIDs)
	case "delete":
		affected = h.manager.BatchDelete(matchedIDs, req.DeleteFile)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "unsupported action: " + action})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": fmt.Sprintf("已成功批量处理 %d 个任务", affected),
		"data": gin.H{
			"action":   action,
			"affected": affected,
		},
	})
}

type MergeEpisodesReq struct {
	Title      string   `json:"title"`
	TaskIDs    []string `json:"taskIds"`
	OutputName string   `json:"outputName"`
}

func (h *DownloadHandler) MergeEpisodes(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	var req MergeEpisodesReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request parameters"})
		return
	}
	req.Title = strings.TrimSpace(req.Title)

	if len(req.TaskIDs) < 2 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "至少需要勾选 2 个已下载完成的分集才能进行合并"})
		return
	}
	// Every ID is looked up individually before the merge starts; an unbounded list
	// would let one request turn into thousands of statements plus a huge ffmpeg run.
	if len(req.TaskIDs) > maxMergeEpisodes {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": fmt.Sprintf("单次最多合并 %d 个分集", maxMergeEpisodes)})
		return
	}

	// Verify ownership and that every episode belongs to the same drama: the output
	// directory is derived from the requested title, so a mixed list would merge unrelated
	// episodes into a file that looks like a single series.
	var seriesTitle string
	for _, tid := range req.TaskIDs {
		t, err := h.db.GetTaskByID(tid)
		if err != nil || t == nil {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "合并列表中存在已删除的任务，请刷新后重试"})
			return
		}
		if currentUser.Role != model.RoleAdmin && t.UserID != currentUser.ID {
			c.JSON(http.StatusForbidden, gin.H{"code": 403, "message": "列表中包含不属于当前用户的任务，无法执行合并"})
			return
		}
		if title := strings.TrimSpace(t.Title); seriesTitle == "" {
			seriesTitle = title
		} else if title != seriesTitle {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "只能合并同一部影视的分集，请按剧集分组选择"})
			return
		}
	}

	mergedTask, err := h.manager.MergeEpisodes(req.Title, req.TaskIDs, req.OutputName, currentUser.ID, currentUser.Username)
	if err != nil {
		internalError(c, "合并分集", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "合并任务已在后台启动",
		"data":    mergedTask,
	})
}

// StreamEvents handles Server-Sent Events (SSE) connections with user event filtering.
// EventSource cannot send request headers, so the client first mints a single-use
// ticket via /api/download/events-ticket and passes that in the query string; the
// session JWT itself never reaches a URL (and therefore never a proxy access log).
func (h *DownloadHandler) StreamEvents(c *gin.Context) {
	userID, tokenVersion, ok := consumeSSETicket(strings.TrimSpace(c.Query("ticket")))
	if !ok {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "事件订阅凭据无效或已过期，请重新连接"})
		return
	}

	user, err := h.db.GetUserByID(userID)
	if err != nil || user == nil || user.Status == 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "用户不存在或已被禁用"})
		return
	}
	if tokenVersion != user.TokenVersion {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "登录凭据已失效，请重新登录"})
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache, no-transform")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	eventChan := h.manager.SubscribeEvents()
	defer h.manager.UnsubscribeEvents(eventChan)

	disconnectChan, unregister := auth.RegisterUserSession(user.ID)
	defer unregister()

	notify := c.Request.Context().Done()
	heartbeatTicker := time.NewTicker(25 * time.Second)
	defer heartbeatTicker.Stop()

	c.Stream(func(w io.Writer) bool {
		select {
		case <-notify:
			return false
		case <-disconnectChan:
			log.Printf("[SSE] Disconnected active session for user %s (%s)", user.Username, user.ID)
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
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	relPath := c.Param("filepath")
	relPath = strings.TrimPrefix(relPath, "/")
	cleanRel := filepath.Clean(relPath)
	if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") || strings.Contains(cleanRel, ":") {
		c.AbortWithStatus(http.StatusForbidden)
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
		c.AbortWithStatus(http.StatusForbidden)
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
			c.AbortWithStatus(http.StatusNotFound)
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
