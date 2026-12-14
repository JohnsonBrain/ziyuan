package crawler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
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
	if ctx.Err() != nil {
		return 0
	}
	start := time.Now()
	total, valid := a.checkSourceList(ctx, src.API)
	if ctx.Err() != nil {
		return 0
	}
	latency := int64(-1)
	if valid {
		latency = max(1, time.Since(start).Milliseconds())
	}
	if err := a.db.UpdateSourceLatency(src, start, latency, total); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("failed to record source latency", "source_id", src.ID, "error", err)
		}
		return 0
	}
	if valid {
		a.recordSourceSuccess(src.ID)
	} else {
		a.recordSourceFailure(src.ID)
	}
	return latency
}

func (a *Aggregator) checkSourceList(ctx context.Context, endpoint string) (*int, bool) {
	reqURL, err := url.Parse(endpoint)
	if err != nil {
		return nil, false
	}

	q := reqURL.Query()
	q.Set("ac", "list")
	q.Set("pagesize", "1")
	reqURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL.String(), nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, false
	}

	const maxBody = 128 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil, false
	}
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if bytes.HasPrefix(body, []byte("<")) {
		var feed struct {
			XMLName xml.Name
			List    *xmlList   `xml:"list"`
			Videos  []xmlVideo `xml:"video"`
		}
		if xml.Unmarshal(body, &feed) != nil || (feed.XMLName.Local != "rss" && feed.XMLName.Local != "root") {
			return nil, false
		}
		if feed.List == nil {
			return nil, feed.XMLName.Local == "root" && len(feed.Videos) > 0
		}
		count := feed.List.RecordCount
		if count != nil && *count < 0 || len(feed.List.Videos) == 0 && (count == nil || *count != 0) {
			return nil, false
		}
		return count, true
	}

	var result struct {
		Code  json.Number `json:"code"`
		Total json.Number `json:"total"`
		List  []struct {
			ID   any    `json:"vod_id"`
			Name string `json:"vod_name"`
		} `json:"list"`
	}
	if json.Unmarshal(body, &result) != nil || result.List == nil ||
		(result.Code != "" && result.Code != "1" && result.Code != "200") {
		return nil, false
	}
	if len(result.List) > 0 && result.List[0].ID == nil && strings.TrimSpace(result.List[0].Name) == "" {
		return nil, false
	}
	if total, err := strconv.Atoi(result.Total.String()); err == nil && total >= 0 {
		return &total, true
	}
	return nil, true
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
			if lat == 0 {
				return
			}
			mu.Lock()
			results[s.ID] = lat
			mu.Unlock()
			slog.Debug("source ping", "source", s.Name, "latency_ms", lat)
		}(src)
	}

	wg.Wait()
	return results
}
