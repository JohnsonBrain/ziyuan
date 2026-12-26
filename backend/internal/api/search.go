package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ziyuan-backend/internal/crawler"

	"github.com/gin-gonic/gin"
)

type SearchHandler struct {
	aggregator *crawler.Aggregator
}

func NewSearchHandler(agg *crawler.Aggregator) *SearchHandler {
	return &SearchHandler{aggregator: agg}
}

// maxSearchSources bounds the ?sources= fan-out. Each selected source costs an outbound request.
const maxSearchSources = 60

// parseSourceIDs normalizes the comma-separated ?sources= parameter: it drops empty and
// duplicate entries and caps the list at maxSearchSources.
func parseSourceIDs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var ids []string
	seen := make(map[string]struct{})
	for part := range strings.SplitSeq(raw, ",") {
		id := strings.TrimSpace(part)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
		if len(ids) >= maxSearchSources {
			break
		}
	}
	return ids
}

func (h *SearchHandler) Search(c *gin.Context) {
	wd := strings.TrimSpace(c.Query("wd"))
	if wd == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "keyword 'wd' cannot be empty"})
		return
	}
	if len([]rune(wd)) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "搜索关键词长度不能超过 100 个字符"})
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}

	sourceIDs := parseSourceIDs(c.Query("sources"))

	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()

	results, err := h.aggregator.SearchSources(ctx, wd, page, sourceIDs)
	if err != nil {
		if ctx.Err() != nil {
			c.JSON(http.StatusGatewayTimeout, gin.H{"code": 504, "message": "上游采集源响应超时，请稍后重试"})
			return
		}
		internalError(c, "搜索资源", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data": gin.H{
			"keyword": wd,
			"page":    page,
			"total":   len(results),
			"results": results,
		},
	})
}

// SearchStream streams aggregated search results progressively using Server-Sent Events (SSE)
func (h *SearchHandler) SearchStream(c *gin.Context) {
	wd := strings.TrimSpace(c.Query("wd"))
	if wd == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "keyword 'wd' cannot be empty"})
		return
	}
	if len([]rune(wd)) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "搜索关键词长度不能超过 100 个字符"})
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}

	sourceIDs := parseSourceIDs(c.Query("sources"))

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache, no-transform")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "Streaming unsupported"})
		return
	}

	flusher.Flush()

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	broken := false
	results, err := h.aggregator.SearchSourcesStream(ctx, wd, page, sourceIDs, func(ev crawler.StreamBatchEvent) {
		if broken {
			return
		}
		data, err := json.Marshal(ev)
		if err != nil {
			return
		}
		if _, writeErr := fmt.Fprintf(c.Writer, "event: batch\ndata: %s\n\n", data); writeErr != nil {
			// The client went away: stop the upstream fan-out instead of collecting
			// results nobody can receive.
			broken = true
			cancel()
			return
		}
		flusher.Flush()
	})
	if broken {
		return
	}

	if err != nil && len(results) == 0 {
		errMsg, _ := json.Marshal(gin.H{"error": err.Error()})
		_, _ = fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", errMsg)
		flusher.Flush()
		return
	}

	// Batches arrive in completion order. Send just the final title order,
	// without retransmitting posters, descriptions and source lists.
	titles := make([]string, len(results))
	for i, result := range results {
		titles[i] = result.Title
	}
	doneData, _ := json.Marshal(gin.H{"total": len(results), "keyword": wd, "orderedTitles": titles})
	_, _ = fmt.Fprintf(c.Writer, "event: done\ndata: %s\n\n", doneData)
	flusher.Flush()
}

func (h *SearchHandler) Detail(c *gin.Context) {
	sourceID := strings.TrimSpace(c.Query("source_id"))
	vodID := strings.TrimSpace(c.Query("vod_id"))

	if sourceID == "" || vodID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "source_id and vod_id are required"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	detail, err := h.aggregator.GetVideoDetail(ctx, sourceID, vodID)
	if err != nil {
		internalError(c, "获取资源详情", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    detail,
	})
}
