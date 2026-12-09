package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

type SettingsHandler struct {
	db  *storage.DB
	mgr *downloader.Manager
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
	var req model.Settings
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
		return
	}

	current, _ := h.db.GetSettings()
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
		if h.mgr != nil {
			if active := h.mgr.GetActiveTaskCount(); active > 0 {
				c.JSON(http.StatusBadRequest, gin.H{
					"code":    400,
					"message": fmt.Sprintf("当前有 %d 个正在下载或合并中的任务，请先暂停所有任务后再修改存储目录", active),
				})
				return
			}
		}
		unfinished, err := h.db.CountUnfinishedTasks()
		if err != nil {
			internalError(c, "检查未完成任务", err)
			return
		}
		if unfinished > 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"code":    400,
				"message": fmt.Sprintf("当前还有 %d 个未完成（等待/暂停/失败）任务，它们会继续写入旧的存储目录。请先完成下载或删除这些任务后再修改存储目录", unfinished),
			})
			return
		}
	}

	if err := h.db.SaveSettings(req); err != nil {
		internalError(c, "保存系统设置", err)
		return
	}

	if h.mgr != nil {
		h.mgr.SetSpeedLimit(req.MaxDownloadSpeedMB)
		h.mgr.TriggerSchedule()
	}

	req.JWTSecret = "******"
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "settings updated successfully", "data": req})
}

type TestFFmpegReq struct {
	FFmpegPath string `json:"ffmpegPath"`
}

func (h *SettingsHandler) TestFFmpeg(c *gin.Context) {
	var req TestFFmpegReq
	_ = c.ShouldBindJSON(&req)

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
	_ = c.ShouldBindJSON(&req)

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

func (h *SettingsHandler) SystemInfo(c *gin.Context) {
	settings, _ := h.db.GetSettings()
	ffmpegPath := downloader.ResolveFFmpegPath(settings.FFmpegPath)
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}

	// Never block the admin page on a probe: a network share, a broken symlink or a
	// wrapper script that waits for stdin used to hang this handler (and its goroutine)
	// forever because exec.Command has no deadline.
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath, "-version")
	cmd.WaitDelay = 2 * time.Second
	hasFFmpeg := cmd.Run() == nil

	diskInfo, _ := downloader.GetDiskSpace(settings.DownloadDir)

	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"hasFFmpeg":   hasFFmpeg,
			"ffmpegPath":  ffmpegPath,
			"downloadDir": settings.DownloadDir,
			"diskSpace":   diskInfo,
		},
	})
}

func (h *SettingsHandler) TempStats(c *gin.Context) {
	if h.mgr == nil {
		c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{}})
		return
	}
	stats, err := h.mgr.GetTempStats()
	if err != nil {
		internalError(c, "获取临时文件统计", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "data": stats})
}

func (h *SettingsHandler) CleanTemp(c *gin.Context) {
	if h.mgr == nil {
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "clean skipped"})
		return
	}

	var req struct {
		CleanAll bool `json:"cleanAll"`
	}
	_ = c.ShouldBindJSON(&req)

	cleaned, freedBytes, freedFormat, err := h.mgr.CleanTempDirs(req.CleanAll)
	if err != nil {
		internalError(c, "清理临时文件", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": fmt.Sprintf("成功清理 %d 个临时分片缓存目录，释放了 %s 磁盘空间", cleaned, freedFormat),
		"data": gin.H{
			"cleanedFolders": cleaned,
			"freedBytes":     freedBytes,
			"freedFormat":    freedFormat,
			"cleanedBytes":   freedBytes,
			"cleanedFormat":  freedFormat,
		},
	})
}

func (h *SettingsHandler) VacuumDB(c *gin.Context) {
	res, err := h.db.VacuumDB()
	if err != nil {
		internalError(c, "数据库压缩整理", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": fmt.Sprintf("数据库压缩整理成功，释放了 %s 空间", res.FreedFormat),
		"data":    res,
	})
}
