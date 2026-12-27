package api

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"

	"github.com/gin-gonic/gin"
)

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

func (h *DownloadHandler) GetPlaylist(c *gin.Context) {
	user := auth.GetCurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}
	title := strings.TrimSpace(c.Query("title"))
	if title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请指定剧名"})
		return
	}
	entries, err := h.db.CompletedPlaylist(user.ID, title)
	if err != nil {
		internalError(c, "获取本地播放列表", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "success", "data": entries})
}
