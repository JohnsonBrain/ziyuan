package api

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ziyuan-backend/internal/crawler"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// maxImportSources bounds a single /api/sources/import request.
const maxImportSources = 1000

type SourceHandler struct {
	db         *storage.DB
	aggregator *crawler.Aggregator
}

func NewSourceHandler(db *storage.DB, agg *crawler.Aggregator) *SourceHandler {
	return &SourceHandler{db: db, aggregator: agg}
}

func (h *SourceHandler) GetSources(c *gin.Context) {
	onlyEnabled := c.Query("only_enabled") == "true"
	sources, err := h.db.GetAllSources(onlyEnabled)
	if err != nil {
		internalError(c, "获取采集源列表", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "success", "data": sources})
}

func (h *SourceHandler) ToggleSource(c *gin.Context) {
	id := c.Param("id")
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
		return
	}

	// Toggling a source that no longer exists used to answer 200, so a stale list in
	// another tab reported success while nothing changed.
	if existing, err := h.db.GetSourceByID(id); err != nil || existing == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "采集源不存在"})
		return
	}

	if err := h.db.ToggleSource(id, req.Enabled); err != nil {
		internalError(c, "更新采集源状态", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "success"})
}

func (h *SourceHandler) BatchToggleSources(c *gin.Context) {
	var req struct {
		IDs     []string `json:"ids"`
		Enabled bool     `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
		return
	}

	if err := h.db.BatchToggleSources(req.IDs, req.Enabled); err != nil {
		internalError(c, "批量更新采集源状态", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "batch toggle success", "data": gin.H{"count": len(req.IDs), "enabled": req.Enabled}})
}

func (h *SourceHandler) DeleteSource(c *gin.Context) {
	id := c.Param("id")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "source id is required"})
		return
	}

	if existing, err := h.db.GetSourceByID(id); err != nil || existing == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "采集源不存在"})
		return
	}

	if err := h.db.DeleteSource(id); err != nil {
		internalError(c, "删除采集源", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "source deleted successfully"})
}

func (h *SourceHandler) BatchDeleteSources(c *gin.Context) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "no source ids provided"})
		return
	}

	affected, err := h.db.BatchDeleteSources(req.IDs)
	if err != nil {
		internalError(c, "批量删除采集源", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "batch delete success", "data": gin.H{"count": affected}})
}

func (h *SourceHandler) DisableOfflineSources(c *gin.Context) {
	affected, err := h.db.BatchDisableOfflineSources()
	if err != nil {
		internalError(c, "停用离线采集源", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": fmt.Sprintf("已成功停用 %d 个离线/超时采集源", affected),
		"data":    gin.H{"disabledCount": affected},
	})
}

func (h *SourceHandler) TestSources(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	results := h.aggregator.TestAllSources(ctx)
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "test completed", "data": results})
}

func (h *SourceHandler) TestSource(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "source id is required"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	src, err := h.db.GetSourceByID(id)
	if err != nil || src == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "采集源未找到"})
		return
	}

	lat := h.aggregator.TestSourceLatency(ctx, *src)
	updated, _ := h.db.GetSourceByID(id)
	total := src.TotalResources
	if updated != nil && updated.TotalResources > 0 {
		total = updated.TotalResources
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "test completed",
		"data": gin.H{
			"id":             id,
			"latencyMs":      lat,
			"totalResources": total,
		},
	})
}

func (h *SourceHandler) AddSource(c *gin.Context) {
	var src model.Source
	if err := c.ShouldBindJSON(&src); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid parameters"})
		return
	}

	src.Name = strings.TrimSpace(src.Name)
	src.API = strings.TrimSpace(src.API)

	if src.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "采集源名称不能为空"})
		return
	}
	if src.API == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "采集源接口地址不能为空"})
		return
	}

	u, err := url.Parse(src.API)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "采集源接口地址必须为有效的 http:// 或 https:// 网址"})
		return
	}

	if crawler.IsDisallowedURL(src.API) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "采集源接口地址禁止使用私有局域网IP或本地回环地址 (SSRF防护)"})
		return
	}

	src.Enabled = true
	src.LatencyMs = -1
	if src.ID == "" {
		hash := md5.Sum([]byte(src.API))
		src.ID = hex.EncodeToString(hash[:8])
	}
	// AddSource is an INSERT OR REPLACE keyed by this API-derived id, so re-adding a known
	// endpoint used to overwrite its name/latency and silently re-enable a source the
	// admin had disabled. Report the conflict instead.
	if existing, lookupErr := h.db.GetSourceByID(src.ID); lookupErr == nil && existing != nil {
		c.JSON(http.StatusConflict, gin.H{
			"code":    409,
			"message": fmt.Sprintf("该采集源接口已存在（%s），请勿重复添加", existing.Name),
		})
		return
	}
	if err := h.db.AddSource(src); err != nil {
		internalError(c, "添加采集源", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "source added successfully", "data": src})
}

func (h *SourceHandler) ExportSources(c *gin.Context) {
	sources, err := h.db.GetAllSources(false)
	if err != nil {
		internalError(c, "导出采集源", err)
		return
	}
	c.Header("Content-Disposition", "attachment; filename=ziyuan-sources.json")
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    sources,
	})
}

type ImportSourceItem struct {
	model.Source
	URL     string `json:"url"`
	Enabled *bool  `json:"enabled"`
}

func (h *SourceHandler) ImportSources(c *gin.Context) {
	raw, readErr := c.GetRawData()
	if readErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "读取采集源列表失败: " + readErr.Error()})
		return
	}

	// Accept a bare array as well as the shape /sources/export serves ({code,message,data}),
	// so an exported file can be imported back without hand-editing.
	var incoming []ImportSourceItem
	if err := json.Unmarshal(raw, &incoming); err != nil {
		var envelope struct {
			Data []ImportSourceItem `json:"data"`
			List []ImportSourceItem `json:"list"`
		}
		if envErr := json.Unmarshal(raw, &envelope); envErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的采集源列表 JSON 格式: " + envErr.Error()})
			return
		}
		incoming = envelope.Data
		if len(incoming) == 0 {
			incoming = envelope.List
		}
	}

	if len(incoming) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "待导入的采集源列表为空"})
		return
	}
	// Each item performs up to two extra lookups, so an unbounded list turns one request
	// into thousands of statements.
	if len(incoming) > maxImportSources {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": fmt.Sprintf("单次最多导入 %d 个采集源", maxImportSources)})
		return
	}

	successCount := 0
	for _, item := range incoming {
		s := item.Source
		s.Name = strings.TrimSpace(s.Name)
		if s.API == "" && item.URL != "" {
			s.API = strings.TrimSpace(item.URL)
		} else {
			s.API = strings.TrimSpace(s.API)
		}
		if s.APIType == "" {
			s.APIType = "json"
		}
		if s.Name == "" || s.API == "" {
			continue
		}
		u, err := url.Parse(s.API)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		if crawler.IsDisallowedURL(s.API) {
			continue
		}
		if s.ID == "" {
			hash := md5.Sum([]byte(s.API))
			s.ID = hex.EncodeToString(hash[:8])
		}
		if item.Enabled != nil {
			s.Enabled = *item.Enabled
		} else {
			existing, err := h.db.GetSourceByID(s.ID)
			if err == nil && existing != nil {
				s.Enabled = existing.Enabled
			} else {
				s.Enabled = true
			}
		}
		if s.LatencyMs == 0 {
			existing, err := h.db.GetSourceByID(s.ID)
			if err == nil && existing != nil && existing.LatencyMs != 0 {
				s.LatencyMs = existing.LatencyMs
			} else {
				s.LatencyMs = -1
			}
		}
		if err := h.db.AddSource(s); err == nil {
			successCount++
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": fmt.Sprintf("成功导入/更新 %d 个采集源", successCount),
		"data": gin.H{
			"imported": successCount,
			"total":    len(incoming),
		},
	})
}
