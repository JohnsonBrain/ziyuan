package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AdminHandler struct {
	db      *storage.DB
	manager *downloader.Manager
}

func NewAdminHandler(db *storage.DB, mgr *downloader.Manager) *AdminHandler {
	return &AdminHandler{db: db, manager: mgr}
}

// BackupDatabase generates and downloads a hot consistent SQLite database backup using atomic VACUUM INTO
func (h *AdminHandler) BackupDatabase(c *gin.Context) {
	tempBackupDir := filepath.Join(os.TempDir(), "zy_backups")
	_ = os.MkdirAll(tempBackupDir, 0700)

	tempFile := filepath.Join(tempBackupDir, fmt.Sprintf("backup_%s.db", uuid.New().String()[:8]))
	if err := h.db.BackupTo(tempFile); err != nil {
		internalError(c, "生成数据库备份快照", err)
		return
	}
	// Delete the snapshot as soon as the response body has been written. The previous
	// implementation removed it from a goroutine after a fixed 5s delay, which truncated
	// large backups mid-download and left full database copies (bcrypt hashes plus the
	// JWT secret) in %TEMP% whenever that delayed removal failed, e.g. on Windows.
	defer func() {
		if removeErr := os.Remove(tempFile); removeErr == nil {
			return
		}
		go func() {
			for attempt := 0; attempt < 20; attempt++ {
				time.Sleep(500 * time.Millisecond)
				if os.Remove(tempFile) == nil {
					return
				}
			}
			slog.Warn("failed to remove temporary database backup snapshot", "file", tempFile)
		}()
	}()

	backupName := fmt.Sprintf("ziyuan-backup-%s.db", time.Now().Format("20060102-150405"))
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, backupName, url.PathEscape(backupName)))
	c.Header("Content-Type", "application/x-sqlite3")
	c.File(tempFile)
}

// GetStats returns comprehensive system dashboard metrics
func (h *AdminHandler) GetStats(c *gin.Context) {
	stats, err := h.db.GetAdminStats()
	if err != nil {
		internalError(c, "获取运营统计数据", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    stats,
	})
}

type DiagnosticStatus string

const (
	DiagPass DiagnosticStatus = "pass"
	DiagWarn DiagnosticStatus = "warn"
	DiagFail DiagnosticStatus = "fail"
)

type DiagnosticItem struct {
	Name       string           `json:"name"`
	Category   string           `json:"category"`
	Status     DiagnosticStatus `json:"status"`
	Summary    string           `json:"summary"`
	Details    string           `json:"details"`
	Suggestion string           `json:"suggestion,omitempty"`
}

type SystemHealthReport struct {
	OverallScore  int              `json:"overallScore"`
	OverallStatus string           `json:"overallStatus"` // "healthy", "warning", "critical"
	DiagnosedAt   string           `json:"diagnosedAt"`
	Items         []DiagnosticItem `json:"items"`
	Summary       string           `json:"summary"`
}

// GetSystemHealth performs comprehensive end-to-end diagnostic checks
func (h *AdminHandler) GetSystemHealth(c *gin.Context) {
	var items []DiagnosticItem
	totalDeduction := 0

	// 1. Database Diagnostic
	dbPath := h.db.GetDBPath()
	dbStart := time.Now()
	pingErr := h.db.Ping()
	dbLatency := time.Since(dbStart).Milliseconds()

	var dbSizeMB, walSizeMB float64
	if fi, err := os.Stat(dbPath); err == nil {
		dbSizeMB = float64(fi.Size()) / (1024 * 1024)
	}
	walPath := dbPath + "-wal"
	if fi, err := os.Stat(walPath); err == nil {
		walSizeMB = float64(fi.Size()) / (1024 * 1024)
	}

	dbItem := DiagnosticItem{
		Name:     "SQLite 数据库",
		Category: "database",
		Status:   DiagPass,
		Summary:  fmt.Sprintf("主库 %.1f MB，WAL %.1f MB，响应 %d ms", dbSizeMB, walSizeMB, dbLatency),
		Details:  fmt.Sprintf("数据库存储路径为 %s。WAL 日志当前占用 %.1f MB，轻量查询探测响应延迟 %d ms。", dbPath, walSizeMB, dbLatency),
	}

	if pingErr != nil {
		dbItem.Status = DiagFail
		dbItem.Details += fmt.Sprintf(" 连接探测失败: %v", pingErr)
		dbItem.Suggestion = "数据库连接异常，请检查磁盘文件占用及读写权限"
		totalDeduction += 25
	} else if walSizeMB > 50 {
		dbItem.Status = DiagWarn
		dbItem.Suggestion = "WAL 日志偏大 (>50MB)，建议在设置中执行 Checkpoint 或数据整理 (Vacuum)"
		totalDeduction += 8
	} else if dbLatency > 150 {
		dbItem.Status = DiagWarn
		dbItem.Suggestion = "数据库轻量探测耗时偏高，请留意磁盘 I/O 压力"
		totalDeduction += 5
	}
	items = append(items, dbItem)

	// 2. Storage Directory & Disk Diagnostic
	settings, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "读取系统配置", err)
		return
	}
	downloadDir := strings.TrimSpace(settings.DownloadDir)
	if downloadDir == "" {
		downloadDir = "./downloads"
	}

	storageItem := DiagnosticItem{
		Name:     "存储空间与权限",
		Category: "storage",
		Status:   DiagPass,
	}

	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		storageItem.Status = DiagFail
		storageItem.Summary = "下载目录无法创建"
		storageItem.Details = fmt.Sprintf("无法创建下载目录 %s: %v", downloadDir, err)
		storageItem.Suggestion = "请检查操作系统权限或在系统设置中更换具有写入权限的目录"
		totalDeduction += 20
	} else {
		probePath := filepath.Join(downloadDir, fmt.Sprintf(".health_probe_%d.tmp", time.Now().UnixNano()))
		if err := os.WriteFile(probePath, []byte("probe"), 0644); err != nil {
			storageItem.Status = DiagFail
			storageItem.Summary = "下载目录无写入权限"
			storageItem.Details = fmt.Sprintf("写入探测文件失败 (%s): %v", probePath, err)
			storageItem.Suggestion = "请为运行当前服务的进程赋予下载目录的写入权限"
			totalDeduction += 20
		} else {
			_ = os.Remove(probePath)

			diskInfo, diskErr := downloader.GetDiskSpace(downloadDir)
			if diskErr != nil {
				storageItem.Status = DiagWarn
				storageItem.Summary = "下载目录可写，未能读取磁盘容量"
				storageItem.Details = fmt.Sprintf("磁盘空间获取错误: %v", diskErr)
			} else {
				storageItem.Summary = fmt.Sprintf("可用 %s / 共 %s (已用 %.1f%%)", diskInfo.AvailableFormat, diskInfo.TotalFormat, diskInfo.UsagePercent)
				storageItem.Details = fmt.Sprintf("目标目录: %s，可用空间 %s，总容量 %s，使用率 %.1f%%。", downloadDir, diskInfo.AvailableFormat, diskInfo.TotalFormat, diskInfo.UsagePercent)

				freeGB := float64(diskInfo.AvailableBytes) / (1024 * 1024 * 1024)
				if freeGB < 1.0 {
					storageItem.Status = DiagFail
					storageItem.Suggestion = "磁盘可用空间不足 1 GB，可能导致新任务下载合并失败，请尽快清理释放空间"
					totalDeduction += 20
				} else if freeGB < 5.0 {
					storageItem.Status = DiagWarn
					storageItem.Suggestion = "磁盘可用空间低于 5 GB，请留意存储余量"
					totalDeduction += 8
				}
			}
		}
	}
	items = append(items, storageItem)

	// 3. FFmpeg Diagnostic
	ffmpegItem := DiagnosticItem{
		Name:     "FFmpeg 转封装引擎",
		Category: "engine",
		Status:   DiagPass,
	}

	targetFFmpeg := downloader.ResolveFFmpegPath(settings.FFmpegPath)
	if targetFFmpeg == "" {
		ffmpegItem.Status = DiagWarn
		ffmpegItem.Summary = "未检测到可执行的 FFmpeg"
		ffmpegItem.Details = "系统 PATH 及默认探测目录中均未发现 ffmpeg 可执行文件。"
		ffmpegItem.Suggestion = "下载 TS 分片转封装 MP4 依赖 FFmpeg。建议在服务器安装 FFmpeg 或在系统设置中指定绝对路径"
		totalDeduction += 15
	} else {
		cmdCtx, cancelCmd := context.WithTimeout(c.Request.Context(), 5*time.Second)
		cmd := exec.CommandContext(cmdCtx, targetFFmpeg, "-version")
		out, err := cmd.CombinedOutput()
		cancelCmd()
		if err != nil {
			ffmpegItem.Status = DiagWarn
			ffmpegItem.Summary = "FFmpeg 检测到但调用异常"
			ffmpegItem.Details = fmt.Sprintf("执行 %s -version 出错: %v", targetFFmpeg, err)
			ffmpegItem.Suggestion = "请验证 FFmpeg 文件完整性或执行权限"
			totalDeduction += 10
		} else {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			firstLine := targetFFmpeg
			if len(lines) > 0 {
				firstLine = strings.TrimSpace(lines[0])
			}
			ffmpegItem.Summary = fmt.Sprintf("就绪: %s", firstLine)
			ffmpegItem.Details = fmt.Sprintf("路径: %s\n版本: %s", targetFFmpeg, firstLine)
		}
	}
	items = append(items, ffmpegItem)

	// 4. Source Health Diagnostic
	sources, err := h.db.GetSourceStats()
	if err != nil {
		internalError(c, "读取采集源状态", err)
		return
	}
	sourceItem, deduction := diagnoseSources(sources)
	totalDeduction += deduction
	items = append(items, sourceItem)

	// 5. Runtime & Concurrency Diagnostic
	goroutines := runtime.NumGoroutine()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	allocMB := float64(mem.Alloc) / (1024 * 1024)
	sysMB := float64(mem.Sys) / (1024 * 1024)

	runtimeItem := DiagnosticItem{
		Name:     "并发与系统运行时",
		Category: "runtime",
		Status:   DiagPass,
		Summary:  fmt.Sprintf("Goroutines: %d，堆内存: %.1f MB，系统保留: %.1f MB", goroutines, allocMB, sysMB),
		Details:  fmt.Sprintf("当前活跃轻量协程: %d，堆内存占用: %.1f MB，操作系统保留: %.1f MB，GC 触发次数: %d。", goroutines, allocMB, sysMB, mem.NumGC),
	}

	if goroutines > 3000 {
		runtimeItem.Status = DiagWarn
		runtimeItem.Suggestion = "活跃协程数较高，请留意是否有长周期阻塞任务"
		totalDeduction += 5
	}
	items = append(items, runtimeItem)

	// Overall Scoring
	overallScore := 100 - totalDeduction
	if overallScore < 0 {
		overallScore = 0
	} else if overallScore > 100 {
		overallScore = 100
	}

	overallStatus, summaryText := diagnosticSummary(items, overallScore)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data": SystemHealthReport{
			OverallScore:  overallScore,
			OverallStatus: overallStatus,
			DiagnosedAt:   time.Now().Format(time.RFC3339),
			Items:         items,
			Summary:       summaryText,
		},
	})
}

func diagnoseSources(s model.SourceStats) (DiagnosticItem, int) {
	item := DiagnosticItem{
		Name: "采集源可用性", Category: "sources", Status: DiagPass,
		Summary: fmt.Sprintf("已启用 %d 个，上次测速在线 %d 个，离线 %d 个，未测速 %d 个", s.EnabledSources, s.OnlineSources, s.CheckedSources-s.OnlineSources, s.EnabledSources-s.CheckedSources),
		Details: fmt.Sprintf("共收录 %d 个采集源，仅统计已启用站点最近一次测速结果。", s.TotalSources),
	}
	switch {
	case s.EnabledSources == 0:
		item.Status = DiagWarn
		item.Suggestion = "请前往采集源管理启用站点"
		return item, 15
	case s.OnlineSources > 0:
		item.Details += fmt.Sprintf("在线站点平均延迟 %d ms。", s.AverageLatencyMs)
		return item, 0
	case s.CheckedSources == s.EnabledSources:
		item.Status = DiagFail
		item.Suggestion = "所有已启用的采集源上次测速均失败，请检查网络并重新测速"
		return item, 15
	default:
		item.Status = DiagWarn
		item.Suggestion = "尚未确认可用的采集源，请在采集源管理中完成测速"
		return item, 0
	}
}

func diagnosticSummary(items []DiagnosticItem, score int) (string, string) {
	// A single failed subsystem must not be masked by a high aggregate score.
	warning := score < 85
	for _, item := range items {
		if item.Status == DiagFail {
			return "critical", "有检查项未通过，请根据下方异常提示排查。"
		}
		warning = warning || item.Status == DiagWarn
	}
	if score < 70 {
		return "critical", "多项指标需要关注，请根据下方建议排查。"
	}
	if warning {
		return "warning", "有检查项需要关注，请查看下方建议。"
	}
	return "healthy", "本次体检所有检查项均已通过。"
}
