package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"ziyuan-backend/internal/auth"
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
			log.Printf("[Admin] Failed to remove temporary database backup snapshot: %s", tempFile)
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

// GetUsers returns list of all registered users
func (h *AdminHandler) GetUsers(c *gin.Context) {
	users, err := h.db.GetAllUsers()
	if err != nil {
		internalError(c, "获取用户列表", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    users,
	})
}

type AdminCreateUserReq struct {
	Username string         `json:"username" binding:"required"`
	Password string         `json:"password" binding:"required"`
	Role     model.UserRole `json:"role"`
}

// CreateUser allows administrator to provision new accounts directly
func (h *AdminHandler) CreateUser(c *gin.Context) {
	var req AdminCreateUserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的用户创建参数"})
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	req.Password = strings.TrimSpace(req.Password)

	if !IsValidUsername(req.Username) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "用户名仅支持 2 到 30 位的中文、字母、数字、下划线及减号"})
		return
	}
	if len(req.Password) < 6 || len(req.Password) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "密码长度需在 6 到 72 个字符之间"})
		return
	}

	if existing, _ := h.db.GetUserByUsername(req.Username); existing != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "该用户名已存在"})
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "密码哈希失败"})
		return
	}

	role := req.Role
	if role != model.RoleAdmin && role != model.RoleUser {
		role = model.RoleUser
	}

	newUser := &model.User{
		ID:           uuid.New().String(),
		Username:     req.Username,
		PasswordHash: hash,
		Role:         role,
		Status:       1,
	}

	if err := h.db.CreateUser(newUser); err != nil {
		internalError(c, "创建用户", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户创建成功",
		"data":    newUser,
	})
}

type UpdateStatusReq struct {
	Status int `json:"status"` // 1: enabled, 0: disabled
}

// requireTargetUser resolves the :id route parameter to an existing account. Without
// this guard every mutation below reported success for IDs that do not exist, so the
// admin UI claimed "已更新/已删除" while nothing changed.
func (h *AdminHandler) requireTargetUser(c *gin.Context, targetID string) *model.User {
	user, err := h.db.GetUserByID(targetID)
	if err != nil || user == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "用户不存在"})
		return nil
	}
	return user
}

// UpdateUserStatus toggles user enable/disable state
func (h *AdminHandler) UpdateUserStatus(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	currentUser := auth.GetCurrentUser(c)
	if currentUser != nil && currentUser.ID == targetID {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "禁止停用自己的管理员账号"})
		return
	}

	var req UpdateStatusReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的状态参数"})
		return
	}

	newStatus := 0
	if req.Status == 1 {
		newStatus = 1
	}

	if err := h.db.UpdateUserStatus(targetID, newStatus); err != nil {
		internalError(c, "更新用户状态", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	if newStatus == 0 {
		auth.DisconnectUserSessions(targetID)
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户状态已更新",
		"data":    gin.H{"id": targetID, "status": newStatus},
	})
}

type UpdateRoleReq struct {
	Role model.UserRole `json:"role" binding:"required"`
}

// UpdateUserRole updates target user role
func (h *AdminHandler) UpdateUserRole(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	currentUser := auth.GetCurrentUser(c)
	if currentUser != nil && currentUser.ID == targetID {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "禁止更改自己的管理权限"})
		return
	}

	var req UpdateRoleReq
	if err := c.ShouldBindJSON(&req); err != nil || (req.Role != model.RoleAdmin && req.Role != model.RoleUser) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的角色参数"})
		return
	}

	if err := h.db.UpdateUserRole(targetID, req.Role); err != nil {
		internalError(c, "更新角色", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	auth.DisconnectUserSessions(targetID)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户角色已更新",
		"data":    gin.H{"id": targetID, "role": req.Role},
	})
}

type ResetPasswordReq struct {
	NewPassword string `json:"newPassword" binding:"required"`
}

// ResetUserPassword allows administrator to reset any user password
func (h *AdminHandler) ResetUserPassword(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	var req ResetPasswordReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的重置密码参数"})
		return
	}

	pwd := strings.TrimSpace(req.NewPassword)
	if len(pwd) < 6 || len(pwd) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "重置密码长度需在 6 到 72 个字符之间"})
		return
	}

	newHash, err := auth.HashPassword(pwd)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "加密处理失败"})
		return
	}

	if err := h.db.UpdateUserPassword(targetID, newHash); err != nil {
		internalError(c, "重置密码", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	auth.DisconnectUserSessions(targetID)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "密码重置成功",
	})
}

// DeleteUser deletes user account and cancels/cleans up any active tasks
func (h *AdminHandler) DeleteUser(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	currentUser := auth.GetCurrentUser(c)
	if currentUser != nil && currentUser.ID == targetID {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "禁止删除自己的账号"})
		return
	}

	// 1. Terminate and cleanup any active download tasks belonging to this user
	if h.manager != nil {
		_ = h.manager.CleanupUserTasks(targetID, false)
	}

	// 2. Delete user account from database
	if err := h.db.DeleteUser(targetID); err != nil {
		internalError(c, "删除用户", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	auth.DisconnectUserSessions(targetID)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户及其任务调度已清除",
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
	settings, _ := h.db.GetSettings()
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
	sources, _ := h.db.GetAllSources(false)
	totalSources := len(sources)
	enabledSources := 0
	aliveSources := 0
	totalLatency := int64(0)
	latencySamples := 0

	for _, s := range sources {
		if s.Enabled {
			enabledSources++
			if s.LatencyMs > 0 && s.LatencyMs < 4000 {
				aliveSources++
				totalLatency += int64(s.LatencyMs)
				latencySamples++
			}
		}
	}

	avgLatency := int64(0)
	if latencySamples > 0 {
		avgLatency = totalLatency / int64(latencySamples)
	}

	sourceItem := DiagnosticItem{
		Name:     "采集源聚合矩阵",
		Category: "sources",
		Status:   DiagPass,
		Summary:  fmt.Sprintf("总计 %d 个源，已启用 %d 个，探活可用 %d 个 (平均延迟 %d ms)", totalSources, enabledSources, aliveSources, avgLatency),
		Details:  fmt.Sprintf("全网 CMS 采集站总计 %d 个，当前已启用 %d 个。经探活验证响应正常站点 %d 个，平均延时 %d ms。", totalSources, enabledSources, aliveSources, avgLatency),
	}

	if enabledSources == 0 {
		sourceItem.Status = DiagWarn
		sourceItem.Suggestion = "当前未启用任何采集源，搜索与播放功能将无法获取在线资源，请前往采集源管理启用"
		totalDeduction += 15
	} else if aliveSources == 0 && enabledSources > 0 && latencySamples == 0 {
		sourceItem.Summary = fmt.Sprintf("总计 %d 个源，已启用 %d 个 (尚未批量测速)", totalSources, enabledSources)
	}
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

	overallStatus := "healthy"
	summaryText := "系统全维指标表现优异，各核心组件均处于健康运转状态。"
	if overallScore < 70 {
		overallStatus = "critical"
		summaryText = "检测到严重系统瓶颈或环境缺失，可能影响影片下载、转码或核心存储，请根据下方建议排查。"
	} else if overallScore < 85 {
		overallStatus = "warning"
		summaryText = "系统核心功能正常运转，但存在若干可优化项，建议查看对应诊断详情。"
	}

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
