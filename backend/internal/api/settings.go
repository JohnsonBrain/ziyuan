package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

type SettingsHandler struct {
	updateMu sync.Mutex
	db       *storage.DB
	mgr      *downloader.Manager
}

func NewSettingsHandler(db *storage.DB, mgr *downloader.Manager) *SettingsHandler {
	return &SettingsHandler{db: db, mgr: mgr}
}

func (h *SettingsHandler) GetSettings(c *gin.Context) {
	settings, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "获取系统设置", err)
		return
	}
	// Mask JWT secret to prevent sensitive secret exposure over the API
	if settings.JWTSecret != "" {
		settings.JWTSecret = "******"
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "success", "data": settings})
}

func (h *SettingsHandler) UpdateSettings(c *gin.Context) {
	var fields map[string]json.RawMessage
	if err := c.ShouldBindJSON(&fields); err != nil || len(fields) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请提供要修改的配置项"})
		return
	}

	// Serialize the entire read/modify/write sequence, including live rate changes.
	h.updateMu.Lock()
	defer h.updateMu.Unlock()
	current, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "读取系统设置", err)
		return
	}
	req := current
	if !applySettingsFields(&req, fields, c.Request.Method != http.MethodPatch) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "配置项名称或参数类型无效"})
		return
	}
	if req.JWTSecret == "" || req.JWTSecret == "******" {
		req.JWTSecret = current.JWTSecret
	}

	// Boundary guards & sanitization
	if req.MaxConcurrentTasks <= 0 {
		req.MaxConcurrentTasks = 3
	} else if req.MaxConcurrentTasks > 20 {
		req.MaxConcurrentTasks = 20
	}

	if req.MaxThreadsPerTask <= 0 {
		req.MaxThreadsPerTask = 8
	} else if req.MaxThreadsPerTask > 32 {
		req.MaxThreadsPerTask = 32
	}

	if req.MinFreeDiskGB < 0 {
		req.MinFreeDiskGB = 1
	} else if req.MinFreeDiskGB > 500 {
		req.MinFreeDiskGB = 500
	}

	// 0 means unlimited. The upper bound keeps the byte-per-second conversion in
	// manager.SetSpeedLimit inside int64 instead of overflowing into a negative rate.
	if req.MaxDownloadSpeedMB < 0 {
		req.MaxDownloadSpeedMB = 0
	} else if req.MaxDownloadSpeedMB > 10000 {
		req.MaxDownloadSpeedMB = 10000
	}

	req.DownloadDir = strings.TrimSpace(req.DownloadDir)
	if req.DownloadDir == "" {
		if current.DownloadDir != "" {
			req.DownloadDir = current.DownloadDir
		} else {
			req.DownloadDir = "./downloads"
		}
	}

	// Safety guard: prevent switching storage roots while download/merge tasks are in progress.
	// Unfinished (pending/paused/failed) tasks matter too: they keep their original absolute
	// FilePath/TempDir and resume into the old root, leaving temp dirs the new root's temp
	// cleaner can never see or reclaim.
	if current.DownloadDir != "" && req.DownloadDir != current.DownloadDir {
		var unfinished int
		unfinished, err = downloader.SaveSettingsIfIdle(h.db, h.mgr, req)
		if unfinished > 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "仍有未完成的下载或合并任务，请先完成或删除它们再修改存储目录",
			})
			return
		}
	} else {
		err = h.db.SaveSettings(req)
	}
	if err != nil {
		internalError(c, "保存系统设置", err)
		return
	}

	if h.mgr != nil {
		if req.MaxDownloadSpeedMB != current.MaxDownloadSpeedMB {
			h.mgr.SetSpeedLimit(req.MaxDownloadSpeedMB)
		}
		if req.MaxConcurrentTasks != current.MaxConcurrentTasks || req.MinFreeDiskGB != current.MinFreeDiskGB || req.DownloadDir != current.DownloadDir {
			h.mgr.TriggerSchedule()
		}
	}

	req.JWTSecret = "******"
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "settings updated successfully", "data": req})
}

// Decode only supplied fields so explicit false and zero remain meaningful.
func applySettingsFields(req *model.Settings, fields map[string]json.RawMessage, legacy bool) bool {
	targets := map[string]any{
		"downloadDir":        &req.DownloadDir,
		"maxConcurrentTasks": &req.MaxConcurrentTasks,
		"maxThreadsPerTask":  &req.MaxThreadsPerTask,
		"enableFFmpeg":       &req.EnableFFmpeg,
		"ffmpegPath":         &req.FFmpegPath,
		"allowRegistration":  &req.AllowRegistration,
		"minFreeDiskGB":      &req.MinFreeDiskGB,
		"maxDownloadSpeedMB": &req.MaxDownloadSpeedMB,
	}
	if legacy {
		targets["jwtSecret"] = &req.JWTSecret
	}
	for key, raw := range fields {
		target, ok := targets[key]
		if !ok || string(raw) == "null" || json.Unmarshal(raw, target) != nil {
			return false
		}
	}
	return true
}

type TestFFmpegReq struct {
	FFmpegPath string `json:"ffmpegPath"`
}

func (h *SettingsHandler) TestFFmpeg(c *gin.Context) {
	var req TestFFmpegReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "FFmpeg 路径参数无效"})
		return
	}

	targetPath := strings.TrimSpace(req.FFmpegPath)
	var resolvedPath string
	if targetPath == "" || targetPath == "ffmpeg" {
		resolvedPath = downloader.ResolveFFmpegPath("")
	} else {
		// User specified a custom path: verify this specific candidate
		if fi, err := os.Stat(targetPath); err == nil && !fi.IsDir() {
			resolvedPath = targetPath
		} else if path, err := exec.LookPath(targetPath); err == nil {
			resolvedPath = path
		} else {
			resolvedPath = ""
		}
	}

	if resolvedPath == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "未能检测到有效的 FFmpeg 可执行文件，请检查填写的路径是否存在且具有执行权限",
			"data": gin.H{
				"valid": false,
			},
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, resolvedPath, "-version")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"code":    400,
			"message": fmt.Sprintf("FFmpeg 执行失败 (%v): %s", err, string(out)),
			"data": gin.H{
				"valid":        false,
				"resolvedPath": resolvedPath,
			},
		})
		return
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	firstLine := ""
	if len(lines) > 0 {
		firstLine = strings.TrimSpace(lines[0])
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "FFmpeg 测试成功，环境就绪",
		"data": gin.H{
			"valid":        true,
			"version":      firstLine,
			"resolvedPath": resolvedPath,
		},
	})
}

type TestDirectoryReq struct {
	Directory string `json:"directory"`
}

// TestDirectory tests if a download directory can be created and has write permission
func (h *SettingsHandler) TestDirectory(c *gin.Context) {
	var req TestDirectoryReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "目录参数无效"})
		return
	}

	dir := strings.TrimSpace(req.Directory)
	if dir == "" {
		dir = "./downloads"
	}

	// 1. Try to create the directory hierarchy
	if err := os.MkdirAll(dir, 0755); err != nil {
		slog.Warn("failed to create target directory", "method", c.Request.Method, "path", c.Request.URL.Path, "dir", dir, "error", err)
		c.JSON(http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "无法创建目标目录，请确认路径格式正确且运行账户拥有写入权限",
			"data": gin.H{
				"valid": false,
				"path":  dir,
			},
		})
		return
	}

	// 2. Perform write probe: create a temporary probe file and delete it
	probeFile := filepath.Join(dir, fmt.Sprintf(".zy_probe_%d.tmp", time.Now().UnixNano()))
	if err := os.WriteFile(probeFile, []byte("write_probe_ok"), 0644); err != nil {
		slog.Warn("failed to write probe in target directory", "method", c.Request.Method, "path", c.Request.URL.Path, "dir", dir, "error", err)
		c.JSON(http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "目标目录不可写，请检查运行账户对该目录的权限",
			"data": gin.H{
				"valid": false,
				"path":  dir,
			},
		})
		return
	}
	_ = os.Remove(probeFile)

	// 3. Inspect disk space
	diskInfo, _ := downloader.GetDiskSpace(dir)
	absPath, _ := filepath.Abs(dir)

	availFormat := "未知"
	if diskInfo != nil && diskInfo.AvailableFormat != "" {
		availFormat = diskInfo.AvailableFormat
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "目录探测成功，具备完整写入权限",
		"data": gin.H{
			"valid":           true,
			"path":            dir,
			"absPath":         absPath,
			"availableFormat": availFormat,
			"diskSpace":       diskInfo,
		},
	})
}
