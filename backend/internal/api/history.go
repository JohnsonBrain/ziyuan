package api

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// Bounds for client-supplied history fields. This row is upserted on every progress
// tick, so unbounded strings would let a single request store megabytes of text, and
// impossible progress values would resume playback at the wrong position.
const (
	maxHistoryTitleLen   = 200
	maxHistoryEpisodeLen = 200
	maxHistorySourceLen  = 100
	maxHistoryPosterLen  = 1024
	maxHistoryDuration   = 24 * 60 * 60 // seconds
)

type HistoryHandler struct {
	db *storage.DB
}

func NewHistoryHandler(db *storage.DB) *HistoryHandler {
	return &HistoryHandler{db: db}
}

// GetHistory returns recent watch history for current user
func (h *HistoryHandler) GetHistory(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	history, err := h.db.GetWatchHistory(currentUser.ID, limit)
	if err != nil {
		internalError(c, "获取观看历史", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    history,
	})
}

// GetVideoHistory returns watch history for a specific video title
func (h *HistoryHandler) GetVideoHistory(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	title := strings.TrimSpace(c.Query("title"))
	if title == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "title is required"})
		return
	}

	episode := strings.TrimSpace(c.Query("episode"))
	history, err := h.db.GetVideoWatchHistory(currentUser.ID, title, episode)
	if err != nil {
		internalError(c, "获取剧集观看历史", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    history,
	})
}

// SaveHistory records or updates playback progress for a video episode
func (h *HistoryHandler) SaveHistory(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	var req model.WatchHistory
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
		return
	}

	req.VideoTitle = strings.TrimSpace(req.VideoTitle)
	req.EpisodeName = strings.TrimSpace(req.EpisodeName)
	req.SourceName = strings.TrimSpace(req.SourceName)
	req.Poster = strings.TrimSpace(req.Poster)
	if req.VideoTitle == "" || req.EpisodeName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "videoTitle and episodeName are required"})
		return
	}
	if len([]rune(req.VideoTitle)) > maxHistoryTitleLen || len([]rune(req.EpisodeName)) > maxHistoryEpisodeLen {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "影片标题或分集名称过长"})
		return
	}
	if len([]rune(req.SourceName)) > maxHistorySourceLen {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "采集源名称过长"})
		return
	}
	if len(req.Poster) > maxHistoryPosterLen {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "封面地址过长"})
		return
	}
	if math.IsNaN(req.DurationSeconds) || math.IsInf(req.DurationSeconds, 0) || req.DurationSeconds < 0 {
		req.DurationSeconds = 0
	} else if req.DurationSeconds > maxHistoryDuration {
		req.DurationSeconds = maxHistoryDuration
	}
	if math.IsNaN(req.ProgressSeconds) || math.IsInf(req.ProgressSeconds, 0) || req.ProgressSeconds < 0 {
		req.ProgressSeconds = 0
	}
	if req.DurationSeconds > 0 && req.ProgressSeconds > req.DurationSeconds {
		req.ProgressSeconds = req.DurationSeconds
	}

	req.UserID = currentUser.ID
	if err := h.db.SaveWatchHistory(&req); err != nil {
		internalError(c, "保存观看历史", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "progress saved",
		"data":    req,
	})
}

// DeleteHistory removes a single watch history entry
func (h *HistoryHandler) DeleteHistory(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	id := c.Param("id")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "id is required"})
		return
	}

	deleted, err := h.db.DeleteWatchHistory(currentUser.ID, id)
	if err != nil {
		internalError(c, "删除观看记录", err)
		return
	}
	if !deleted {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "观看记录不存在或已被删除"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "history deleted",
	})
}

// ClearHistory deletes all watch history entries for current user
func (h *HistoryHandler) ClearHistory(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	if err := h.db.ClearWatchHistory(currentUser.ID); err != nil {
		internalError(c, "清空观看记录", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "history cleared",
	})
}
