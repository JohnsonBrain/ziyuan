package crawler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/model"
)

// TestSourceLatency pings a source and measures round-trip time in milliseconds
func (a *Aggregator) TestSourceLatency(ctx context.Context, src model.Source) int64 {
	recordFailure := func() {
		if ctx.Err() == context.Canceled {
			return
		}
		a.recordSourceFailure(src.ID)
		if err := a.db.UpdateSourceLatency(src.ID, -1, src.TotalResources); err != nil {
			slog.Warn("failed to record source latency failure", "source_id", src.ID, "error", err)
		}
	}

	reqURL, err := url.Parse(src.API)
	if err != nil {
		recordFailure()
		return -1
	}

	q := reqURL.Query()
	q.Set("ac", "list")
	q.Set("pagesize", "1")
	reqURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL.String(), nil)
	if err != nil {
		recordFailure()
		return -1
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	start := time.Now()
	resp, err := a.client.Do(req)
	if err != nil {
		recordFailure()
		return -1
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		recordFailure()
		return -1
	}

	latency := time.Since(start).Milliseconds()

	// Lightweight parsing of total resources from MacCMS list response
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))

	var pingResp struct {
		Total any `json:"total"`
	}
	totalResources := 0
	if err := json.Unmarshal(body, &pingResp); err == nil && pingResp.Total != nil {
		switch v := pingResp.Total.(type) {
		case float64:
			totalResources = int(v)
		case string:
			totalResources, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}

	a.recordSourceSuccess(src.ID)
	if err := a.db.UpdateSourceLatency(src.ID, latency, totalResources); err != nil {
		slog.Warn("failed to record source latency", "source_id", src.ID, "error", err)
	}
	return latency
}

// TestAllSources runs latency tests on sources concurrently
func (a *Aggregator) TestAllSources(ctx context.Context) map[string]int64 {
	sources, err := a.db.GetAllSources(false)
	if err != nil {
		return nil
	}

	results := make(map[string]int64)
	var mu sync.Mutex
	var wg sync.WaitGroup

	sem := make(chan struct{}, 15)

	for _, src := range sources {
		wg.Add(1)
		go func(s model.Source) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			lat := a.TestSourceLatency(ctx, s)
			mu.Lock()
			results[s.ID] = lat
			mu.Unlock()
			slog.Debug("source ping", "source", s.Name, "latency_ms", lat)
		}(src)
	}

	wg.Wait()
	return results
}
