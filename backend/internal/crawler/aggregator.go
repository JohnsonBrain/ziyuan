package crawler

import (
	"context"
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

type sourceEndpoint struct {
	id  string
	api string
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
	breakers    map[sourceEndpoint]*sourceBreaker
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
		breakers:     make(map[sourceEndpoint]*sourceBreaker),
		revalidating: make(map[string]struct{}),
	}
	return agg
}

// SearchSources searches multiple sources concurrently with in-memory caching and singleflight deduplication
func (a *Aggregator) SearchSources(ctx context.Context, keyword string, page int, sourceIDs []string) ([]model.AggregatedVideo, error) {
	cacheKey := a.searchKey(keyword, page, sourceIDs)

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
		return a.searchStream(fetchCtx, keyword, page, sourceIDs, cacheKey, nil)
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

func (a *Aggregator) searchKey(keyword string, page int, sourceIDs []string) string {
	return fmt.Sprintf("search:%d:%q:%d:%q", a.db.SourceRevision(), strings.TrimSpace(keyword), page, sourceIDs)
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

	newRemarks := strings.TrimSpace(item.VodRemarks)
	candidate := model.AggregatedSource{
		SourceID:   src.ID,
		SourceName: src.Name,
		VodID:      item.VodID,
		VodRemarks: newRemarks,
		VodTime:    item.VodTime,
		LatencyMs:  src.LatencyMs,
	}
	duplicate := false
	for idx, existing := range agg.Sources {
		if existing.SourceID != src.ID && existing.SourceName != src.Name {
			continue
		}
		previousRemarks := strings.TrimSpace(existing.VodRemarks)
		sameVideo := existing.SourceID == src.ID && fmt.Sprint(existing.VodID) == fmt.Sprint(item.VodID)
		if !sameVideo && previousRemarks != "" && newRemarks != "" && previousRemarks != newRemarks {
			continue
		}
		if previousRemarks == "" && newRemarks != "" {
			agg.Sources[idx] = candidate
		}
		duplicate = true
		break
	}

	if !duplicate {
		agg.Sources = append(agg.Sources, candidate)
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

	return readCMSVideos(resp.Body)
}
