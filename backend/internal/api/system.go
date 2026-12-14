package api

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"time"

	"ziyuan-backend/internal/downloader"

	"github.com/gin-gonic/gin"
)

func (h *SettingsHandler) SystemInfo(c *gin.Context) {
	settings, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "读取系统配置", err)
		return
	}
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
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "清理参数无效"})
			return
		}
	}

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
