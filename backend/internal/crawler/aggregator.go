package crawler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

type cacheEntry struct {
	results []model.AggregatedVideo
	expires time.Time
}

type detailCacheEntry struct {
	detail     *model.VideoDetail
	expires    time.Time
	staleUntil time.Time
}

type sourceBreaker struct {
	consecutiveFailures int
	circuitOpenUntil    time.Time
}

type StreamBatchEvent struct {
	SourceName      string                  `json:"source"`
	FinishedSources int                     `json:"finishedSources"`
	TotalSources    int                     `json:"totalSources"`
	Items           []model.AggregatedVideo `json:"items"`
}

type Aggregator struct {
	db          *storage.DB
	client      *http.Client
	cache       map[string]cacheEntry
	detailCache map[string]detailCacheEntry
	mu          sync.RWMutex
	sf          *SingleFlight
	breakers    map[string]*sourceBreaker
	breakerMu   sync.RWMutex
	// revalidating tracks detail cache keys with an in-flight background refresh,
	// guarded by mu, so a stale entry spawns one goroutine instead of one per request.
	revalidating map[string]struct{}
}

func NewAggregator(db *storage.DB) *Aggregator {
	agg := &Aggregator{
		db:           db,
		client:       NewHTTPClient(8 * time.Second),
		cache:        make(map[string]cacheEntry),
		detailCache:  make(map[string]detailCacheEntry),
		sf:           NewSingleFlight(),
		breakers:     make(map[string]*sourceBreaker),
		revalidating: make(map[string]struct{}),
	}
	// Periodically evict expired cache entries to prevent memory leaks
	go agg.startCacheCleaner(5 * time.Minute)
	return agg
}

// SearchSources searches multiple sources concurrently with in-memory caching and singleflight deduplication
func (a *Aggregator) SearchSources(ctx context.Context, keyword string, page int, sourceIDs []string) ([]model.AggregatedVideo, error) {
	cacheKey := fmt.Sprintf("%s_%d_%s", strings.TrimSpace(keyword), page, strings.Join(sourceIDs, ","))

	a.mu.RLock()
	if entry, found := a.cache[cacheKey]; found && time.Now().Before(entry.expires) {
		a.mu.RUnlock()
		return entry.results, nil
	}
	a.mu.RUnlock()

	// Suppress duplicate in-flight upstream scrape requests with independent background context.
	// We use a 6.8s soft timeout window so that when aggregating across 60 sources, partial results
	// are always cleanly assembled and returned before the HTTP handler's 8s request deadline expires.
	resChan := a.sf.DoChan(cacheKey, func() (any, error) {
		fetchCtx, fetchCancel := context.WithTimeout(context.Background(), 6800*time.Millisecond)
		defer fetchCancel()
		return a.doSearchSources(fetchCtx, keyword, page, sourceIDs, cacheKey)
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-resChan:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]model.AggregatedVideo), nil
	}
}

func (a *Aggregator) doSearchSources(fetchCtx context.Context, keyword string, page int, sourceIDs []string, cacheKey string) ([]model.AggregatedVideo, error) {
	return a.SearchSourcesStream(fetchCtx, keyword, page, sourceIDs, nil)
}

func mergeVodItemIntoAggregated(groupMap map[string]*model.AggregatedVideo, order *[]string, src model.Source, item model.CMSVodItem) *model.AggregatedVideo {
	title := strings.TrimSpace(item.VodName)
	if title == "" {
		return nil
	}

	normKey := normalizeTitle(title)
	agg, exists := groupMap[normKey]
	if !exists {
		agg = &model.AggregatedVideo{
			Title:    title,
			TypeName: item.TypeName,
			Year:     item.VodYear,
			Area:     item.VodArea,
			Poster:   item.VodPic,
			Remarks:  item.VodRemarks,
			Actor:    item.VodActor,
			Director: item.VodDirector,
			Content:  cleanHTML(item.VodContent),
			Sources:  make([]model.AggregatedSource, 0),
		}
		groupMap[normKey] = agg
		*order = append(*order, normKey)
	}

	// Check for duplicates in agg.Sources to prevent redundant switches in player and card UI
	isDup := false
	newRemarks := strings.TrimSpace(item.VodRemarks)
	for idx, existing := range agg.Sources {
		// 1. Exact match by SourceID and VodID
		if existing.SourceID == src.ID && fmt.Sprintf("%v", existing.VodID) == fmt.Sprintf("%v", item.VodID) {
			isDup = true
			break
		}
		// 2. Same SourceID: if existing remarks match or new remarks are empty
		if existing.SourceID == src.ID {
			if strings.TrimSpace(existing.VodRemarks) == newRemarks || newRemarks == "" {
				isDup = true
				break
			}
			// If existing had empty remarks but new has remarks, upgrade existing
			if strings.TrimSpace(existing.VodRemarks) == "" && newRemarks != "" {
				agg.Sources[idx].VodRemarks = newRemarks
				agg.Sources[idx].VodID = item.VodID
				isDup = true
				break
			}
		}
		// 3. Same SourceName with identical remarks (e.g. mirror CMS sources)
		if existing.SourceName == src.Name {
			if strings.TrimSpace(existing.VodRemarks) == newRemarks || newRemarks == "" {
				isDup = true
				break
			}
			if strings.TrimSpace(existing.VodRemarks) == "" && newRemarks != "" {
				agg.Sources[idx].VodRemarks = newRemarks
				agg.Sources[idx].VodID = item.VodID
				agg.Sources[idx].SourceID = src.ID
				isDup = true
				break
			}
		}
	}

	if !isDup {
		agg.Sources = append(agg.Sources, model.AggregatedSource{
			SourceID:   src.ID,
			SourceName: src.Name,
			VodID:      item.VodID,
			VodRemarks: item.VodRemarks,
			VodTime:    item.VodTime,
			LatencyMs:  src.LatencyMs,
		})
	}

	if agg.Poster == "" && item.VodPic != "" {
		agg.Poster = item.VodPic
	}
	if agg.Actor == "" && item.VodActor != "" {
		agg.Actor = item.VodActor
	}
	if agg.Content == "" && item.VodContent != "" {
		agg.Content = cleanHTML(item.VodContent)
	}

	return agg
}

func (a *Aggregator) searchSingleSource(ctx context.Context, src model.Source, keyword string, page int) ([]model.CMSVodItem, error) {
	reqURL, err := url.Parse(src.API)
	if err != nil {
		return nil, err
	}

	q := reqURL.Query()
	q.Set("ac", "detail")
	q.Set("wd", keyword)
	if page > 1 {
		q.Set("pg", fmt.Sprintf("%d", page))
	}
	reqURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("http status %d", resp.StatusCode)
	}

	// Limit response size to 8MB to protect against OOM memory spikes from rogue CMS endpoints
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}

	// Strip UTF-8 BOM if present
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))

	var cmsResp model.CMSResponse
	if err := json.Unmarshal(body, &cmsResp); err != nil {
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
			if xmlResp, xmlErr := ParseXMLCMSResponse(body); xmlErr == nil && xmlResp != nil {
				return xmlResp.List, nil
			}
		}
		return nil, err
	}

	return cmsResp.List, nil
}

// GetVideoDetail retrieves video details for a specific source and vodId with in-memory caching and singleflight deduplication.
