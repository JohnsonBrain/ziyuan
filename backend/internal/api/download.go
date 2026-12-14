package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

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

// Caps on concurrent SSE streams so a client opening many tabs cannot pin an
// unbounded number of goroutines and sockets on the server.
const (
	maxSSEConnectionsGlobal  = 200
	maxSSEConnectionsPerUser = 5
)

type DownloadHandler struct {
	db      *storage.DB
	manager *downloader.Manager

	sseMu      sync.Mutex
	sseTotal   int
	ssePerUser map[string]int
}

func NewDownloadHandler(db *storage.DB, mgr *downloader.Manager) *DownloadHandler {
	return &DownloadHandler{db: db, manager: mgr, ssePerUser: make(map[string]int)}
}

// acquireSSESlot reserves a concurrency slot for a streaming download listener,
// enforcing both a global and a per-user cap. Returns false when either is full.
func (h *DownloadHandler) acquireSSESlot(userID string) bool {
	h.sseMu.Lock()
	defer h.sseMu.Unlock()
	if h.sseTotal >= maxSSEConnectionsGlobal || h.ssePerUser[userID] >= maxSSEConnectionsPerUser {
		return false
	}
	h.sseTotal++
	h.ssePerUser[userID]++
	return true
}

func (h *DownloadHandler) releaseSSESlot(userID string) {
	h.sseMu.Lock()
	defer h.sseMu.Unlock()
	if h.sseTotal > 0 {
		h.sseTotal--
	}
	if n := h.ssePerUser[userID]; n <= 1 {
		delete(h.ssePerUser, userID)
	} else {
		h.ssePerUser[userID] = n - 1
	}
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
	req.AutoMergeBatchID = strings.TrimSpace(req.AutoMergeBatchID)
	if req.MoreEpisodes && (!req.AutoMerge || req.AutoMergeBatchID == "") {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "分批合并需要指定合并批次"})
		return
	}
	if req.AutoMerge && len(validEpisodes) != len(req.Episodes) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "部分分集的播放地址无效，无法自动合并"})
		return
	}
	req.Episodes = validEpisodes

	createdTasks, err := h.manager.CreateTasksBatchWithBatchID(req.Title, req.SourceName, currentUser.ID, currentUser.Username, req.Episodes, req.AutoMerge, req.AutoMergeBatchID, req.MoreEpisodes)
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
		counts, err := h.db.GetTaskCounts(targetUserID)
		if err != nil {
			internalError(c, "获取任务统计", err)
			return
		}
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
