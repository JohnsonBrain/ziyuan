package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"

	"github.com/gin-gonic/gin"
)

// Omitting taskIds deliberately targets a group. An explicit null or empty
// selection must never have the same effect.
type batchTaskIDs []string

func (ids *batchTaskIDs) UnmarshalJSON(data []byte) error {
	var values []string
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if len(values) == 0 {
		return fmt.Errorf("taskIds must not be empty")
	}
	*ids = values
	return nil
}

type BatchActionReq struct {
	Action     string       `json:"action"`     // "pause" | "resume" | "retry" | "delete"
	TaskIDs    batchTaskIDs `json:"taskIds"`    // optional: specific IDs to operate on
	DeleteFile bool         `json:"deleteFile"` // for delete action: whether to remove physical file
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
	statusFilter := strings.ToLower(strings.TrimSpace(c.Query("status")))
	if action == "delete" && len(req.TaskIDs) == 0 && statusFilter == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "删除任务需指定任务编号或状态"})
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
		if len(req.TaskIDs) == 0 || action != "delete" {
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
				if string(t.Status) != statusFilter {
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
		affected, err = h.manager.DeleteTasks(matchedIDs, req.DeleteFile)
		if err != nil {
			internalError(c, fmt.Sprintf("已删除 %d 个任务，清理其余任务", affected), err)
			return
		}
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
	seen := make(map[string]bool, len(req.TaskIDs))
	for _, tid := range req.TaskIDs {
		if seen[tid] {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "合并列表中包含重复的分集任务", "data": nil})
			return
		}
		seen[tid] = true
		t, err := h.db.GetTaskByID(tid)
		if err != nil || t == nil {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "合并列表中存在已删除的任务，请刷新后重试"})
			return
		}
		if currentUser.Role != model.RoleAdmin && t.UserID != currentUser.ID {
			c.JSON(http.StatusForbidden, gin.H{"code": 403, "message": "列表中包含不属于当前用户的任务，无法执行合并"})
			return
		}
		if req.Title == "" {
			req.Title = strings.TrimSpace(t.Title)
		}
		if strings.TrimSpace(t.Title) != req.Title {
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
