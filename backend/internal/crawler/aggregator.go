package crawler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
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

func (a *Aggregator) startCacheCleaner(interval time.Duration) {
	ticker := time.NewTicker(interval)
	for range ticker.C {
		a.cleanExpiredCache()
	}
}

func (a *Aggregator) cleanExpiredCache() {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()

	for k, v := range a.cache {
		if now.After(v.expires) {
			delete(a.cache, k)
		}
	}
	for k, v := range a.detailCache {
		if now.After(v.staleUntil) {
			delete(a.detailCache, k)
		}
	}
}

const (
	maxCacheEntries       = 500
	maxDetailCacheEntries = 1000
)

func (a *Aggregator) setDetailCache(key string, detail *model.VideoDetail) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	if len(a.detailCache) >= maxDetailCacheEntries {
		for k, v := range a.detailCache {
			if now.After(v.staleUntil) {
				delete(a.detailCache, k)
			}
		}
	}

	if len(a.detailCache) >= maxDetailCacheEntries {
		var oldestKey string
		var earliestExpiry time.Time
		for k, v := range a.detailCache {
			if oldestKey == "" || v.staleUntil.Before(earliestExpiry) {
				oldestKey = k
				earliestExpiry = v.staleUntil
			}
		}
		if oldestKey != "" {
			delete(a.detailCache, oldestKey)
		}
	}

	a.detailCache[key] = detailCacheEntry{
		detail:     detail,
		expires:    now.Add(10 * time.Minute),
		staleUntil: now.Add(40 * time.Minute),
	}
}

func (a *Aggregator) setCache(key string, results []model.AggregatedVideo) {
	a.mu.Lock()
	defer a.mu.Unlock()

	// If cache exceeds max capacity, first purge expired entries
	if len(a.cache) >= maxCacheEntries {
		now := time.Now()
		for k, v := range a.cache {
			if now.After(v.expires) {
				delete(a.cache, k)
			}
		}
	}

	// If still at capacity, evict the earliest expiring entry
	if len(a.cache) >= maxCacheEntries {
		var oldestKey string
		var earliestExpiry time.Time
		for k, v := range a.cache {
			if oldestKey == "" || v.expires.Before(earliestExpiry) {
				oldestKey = k
				earliestExpiry = v.expires
			}
		}
		if oldestKey != "" {
			delete(a.cache, oldestKey)
		}
	}

	a.cache[key] = cacheEntry{
		results: results,
		expires: time.Now().Add(5 * time.Minute),
	}
}

// isCircuitOpen checks if the target source has repeatedly timed out or failed and is temporarily in cooldown
func (a *Aggregator) isCircuitOpen(sourceID string) bool {
	a.breakerMu.RLock()
	defer a.breakerMu.RUnlock()
	if b, ok := a.breakers[sourceID]; ok {
		if b.consecutiveFailures >= 3 && time.Now().Before(b.circuitOpenUntil) {
			return true
		}
	}
	return false
}

// recordSourceSuccess resets consecutive failure counters on successful response
func (a *Aggregator) recordSourceSuccess(sourceID string) {
	a.breakerMu.Lock()
	defer a.breakerMu.Unlock()
	if b, ok := a.breakers[sourceID]; ok {
		b.consecutiveFailures = 0
		b.circuitOpenUntil = time.Time{}
	}
}

// recordSourceFailure increments failures and trips the circuit breaker for 10 minutes after 3 consecutive failures
func (a *Aggregator) recordSourceFailure(sourceID string) {
	a.breakerMu.Lock()
	defer a.breakerMu.Unlock()
	b, ok := a.breakers[sourceID]
	if !ok {
		b = &sourceBreaker{}
		a.breakers[sourceID] = b
	}
	b.consecutiveFailures++
	if b.consecutiveFailures >= 3 {
		b.circuitOpenUntil = time.Now().Add(10 * time.Minute)
		log.Printf("[CircuitBreaker] 采集源 %s 连续失败 %d 次，已触发熔断保护 (冷却 10 分钟)", sourceID, b.consecutiveFailures)
	}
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

// SearchSourcesStream searches sources concurrently and streams progressive results as each source responds
func (a *Aggregator) SearchSourcesStream(
	ctx context.Context,
	keyword string,
	page int,
	sourceIDs []string,
	onBatch func(event StreamBatchEvent),
) ([]model.AggregatedVideo, error) {
	cacheKey := fmt.Sprintf("%s_%d_%s", strings.TrimSpace(keyword), page, strings.Join(sourceIDs, ","))

	// Check cache
	a.mu.RLock()
	if entry, found := a.cache[cacheKey]; found && time.Now().Before(entry.expires) {
		a.mu.RUnlock()
		if onBatch != nil {
			onBatch(StreamBatchEvent{
				SourceName:      "本地缓存",
				FinishedSources: 1,
				TotalSources:    1,
				Items:           entry.results,
			})
		}
		return entry.results, nil
	}
	a.mu.RUnlock()

	var targetSources []model.Source
	var err error

	if len(sourceIDs) > 0 {
		for _, id := range sourceIDs {
			src, err := a.db.GetSourceByID(id)
			if err == nil && src.Enabled {
				targetSources = append(targetSources, *src)
			}
		}
	} else {
		targetSources, err = a.db.GetAllSources(true)
		if err != nil {
			return nil, err
		}
		// Smart 3-tier priority scheduling:
		// Tier 1: Tested responsive sources (LatencyMs > 0), ordered by lowest latency first
		// Tier 2: Untested candidate sources (LastCheckAt == nil), ordered by resource volume descending
		// Tier 3: Confirmed offline/timed-out sources (LastCheckAt != nil && LatencyMs <= 0), relegated to the end
		getTier := func(s *model.Source) int {
			if s.LatencyMs > 0 {
				return 1
			}
			if s.LastCheckAt.IsZero() {
				return 2
			}
			return 3
		}

		sort.SliceStable(targetSources, func(i, j int) bool {
			tierI := getTier(&targetSources[i])
			tierJ := getTier(&targetSources[j])
			if tierI != tierJ {
				return tierI < tierJ
			}
			if tierI == 1 {
				return targetSources[i].LatencyMs < targetSources[j].LatencyMs
			}
			return targetSources[i].TotalResources > targetSources[j].TotalResources
		})
		// Circuit Breaker: filter out sources currently in circuit breaker cooldown first
		var healthySources []model.Source
		for _, s := range targetSources {
			if !a.isCircuitOpen(s.ID) {
				healthySources = append(healthySources, s)
			}
		}
		targetSources = healthySources

		// High-coverage aggregation: expand from legacy 25 to up to 60 sources
		if len(targetSources) > 60 {
			targetSources = targetSources[:60]
		}
	}

	if len(targetSources) == 0 {
		return []model.AggregatedVideo{}, nil
	}

	type searchResult struct {
		source model.Source
		items  []model.CMSVodItem
	}

	totalSources := len(targetSources)
	resultChan := make(chan searchResult, totalSources)
	var wg sync.WaitGroup
	// Concurrency worker semaphore: expanded to 28 for faster throughput across 60 sources
	sem := make(chan struct{}, 28)

	fetchCtx, fetchCancel := context.WithTimeout(ctx, 6800*time.Millisecond)
	defer fetchCancel()

	for _, src := range targetSources {
		wg.Add(1)
		go func(s model.Source) {
			defer wg.Done()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-fetchCtx.Done():
				resultChan <- searchResult{source: s, items: nil}
				return
			}

			// Adaptive Crawl Timeout based on historically tested source latency:
			// 1. Highly responsive sources (LatencyMs <= 600ms): 2.2s timeout
			// 2. Medium responsiveness (LatencyMs <= 1800ms): 3.2s timeout
			// 3. High latency or untested sources: 3.8s timeout
			timeout := 3800 * time.Millisecond
			if s.LatencyMs > 0 && s.LatencyMs <= 600 {
				timeout = 2200 * time.Millisecond
			} else if s.LatencyMs > 600 && s.LatencyMs <= 1800 {
				timeout = 3200 * time.Millisecond
			}

			singleCtx, singleCancel := context.WithTimeout(fetchCtx, timeout)
			defer singleCancel()

			items, err := a.searchSingleSource(singleCtx, s, keyword, page)
			if err != nil {
				// Only blame the source when the source itself ran out of time. If the
				// parent context is done, the client disconnected or the global deadline
				// expired; counting those as failures used to trip the circuit breaker
				// for completely healthy sources after three abandoned searches.
				if fetchCtx.Err() == nil {
					a.recordSourceFailure(s.ID)
				}
				resultChan <- searchResult{source: s, items: nil}
				return
			}
			a.recordSourceSuccess(s.ID)
			resultChan <- searchResult{source: s, items: items}
		}(src)
	}

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	groupMap := make(map[string]*model.AggregatedVideo)
	var order []string
	var finishedCount int

	for res := range resultChan {
		finishedCount++
		var batchVideos []model.AggregatedVideo

		for _, item := range res.items {
			agg := mergeVodItemIntoAggregated(groupMap, &order, res.source, item)
			if agg != nil {
				batchVideos = append(batchVideos, *agg)
			}
		}

		if onBatch != nil && (len(batchVideos) > 0 || finishedCount == totalSources) {
			onBatch(StreamBatchEvent{
				SourceName:      res.source.Name,
				FinishedSources: finishedCount,
				TotalSources:    totalSources,
				Items:           batchVideos,
			})
		}
	}

	results := make([]model.AggregatedVideo, 0, len(order))
	for _, k := range order {
		agg := groupMap[k]
		sortSourcesByQuality(agg.Sources)
		results = append(results, *agg)
	}

	// Smart relevance scoring: exact title match > prefix match > contains match > popularity
	cleanKw := strings.ToLower(strings.TrimSpace(keyword))
	calcScore := func(title string, sourcesCount int) int {
		score := sourcesCount * 10
		if title == cleanKw {
			score += 2000
		} else if strings.HasPrefix(title, cleanKw) {
			score += 1000
		} else if strings.Contains(title, cleanKw) {
			score += 500
		}
		// Penalty for long noisy titles that dilute keyword relevance
		diff := len([]rune(title)) - len([]rune(cleanKw))
		if diff > 0 {
			score -= min(200, diff*5)
		}
		return score
	}

	sort.SliceStable(results, func(i, j int) bool {
		titleI := strings.ToLower(strings.TrimSpace(results[i].Title))
		titleJ := strings.ToLower(strings.TrimSpace(results[j].Title))
		return calcScore(titleI, len(results[i].Sources)) > calcScore(titleJ, len(results[j].Sources))
	})

	if fetchCtx.Err() != nil {
		// The global deadline (or the client going away) cut the fan-out short, so this
		// result set is still missing whichever sources had not answered yet. Caching it
		// for 5 minutes made those sources look permanently empty for every user.
		if len(results) == 0 {
			return nil, fetchCtx.Err()
		}
		return results, nil
	}

	// Cache populated result for 5 minutes with capacity bounding
	a.setCache(cacheKey, results)

	return results, nil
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
// Employs a Stale-While-Revalidate (SWR) cache strategy:
// 1. Fresh (<10m): Returns cached detail instantly.
// 2. Stale (10m~40m): Returns cached detail immediately for sub-millisecond response, while triggering a background revalidation.
// 3. Expired / Miss: Performs synchronous singleflight fetch.
func (a *Aggregator) GetVideoDetail(ctx context.Context, sourceID string, vodID any) (*model.VideoDetail, error) {
	cacheKey := fmt.Sprintf("detail_%s_%v", sourceID, vodID)
	now := time.Now()

	a.mu.RLock()
	entry, found := a.detailCache[cacheKey]
	if found {
		if now.Before(entry.expires) {
			a.mu.RUnlock()
			return entry.detail, nil
		}
		if now.Before(entry.staleUntil) {
			staleDetail := entry.detail
			a.mu.RUnlock()

			// Launch non-blocking background revalidation, at most one per cache key.
			// The stale window lasts up to 30 minutes; spawning a goroutine per request
			// let a failing source pile up one blocked goroutine per viewer.
			a.mu.Lock()
			_, alreadyRevalidating := a.revalidating[cacheKey]
			if !alreadyRevalidating {
				a.revalidating[cacheKey] = struct{}{}
			}
			a.mu.Unlock()

			if !alreadyRevalidating {
				go func() {
					defer func() {
						a.mu.Lock()
						delete(a.revalidating, cacheKey)
						a.mu.Unlock()
					}()
					_, _ = a.sf.Do(cacheKey, func() (any, error) {
						fetchCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						return a.doGetVideoDetail(fetchCtx, sourceID, vodID, cacheKey)
					})
				}()
			}

			return staleDetail, nil
		}
	}
	a.mu.RUnlock()

	ch := a.sf.DoChan(cacheKey, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return a.doGetVideoDetail(fetchCtx, sourceID, vodID, cacheKey)
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		if d, ok := res.Val.(*model.VideoDetail); ok {
			return d, nil
		}
		return nil, fmt.Errorf("unexpected detail result type")
	}
}

func (a *Aggregator) doGetVideoDetail(ctx context.Context, sourceID string, vodID any, cacheKey string) (*model.VideoDetail, error) {
	src, err := a.db.GetSourceByID(sourceID)
	if err != nil {
		return nil, fmt.Errorf("source not found: %w", err)
	}

	reqURL, err := url.Parse(src.API)
	if err != nil {
		return nil, err
	}

	q := reqURL.Query()
	q.Set("ac", "detail")
	q.Set("ids", fmt.Sprintf("%v", vodID))
	reqURL.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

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
				cmsResp = *xmlResp
			} else {
				return nil, fmt.Errorf("failed to parse response: %w", err)
			}
		} else {
			return nil, fmt.Errorf("failed to parse response: %w", err)
		}
	}

	if len(cmsResp.List) == 0 {
		return nil, fmt.Errorf("video not found in source")
	}

	item := cmsResp.List[0]
	playlists := ParsePlaylists(item.VodPlayFrom, item.VodPlayURL)

	detail := &model.VideoDetail{
		SourceID:   src.ID,
		SourceName: src.Name,
		VodID:      item.VodID,
		VodName:    item.VodName,
		TypeName:   item.TypeName,
		VodPic:     item.VodPic,
		VodActor:   item.VodActor,
		VodRemarks: item.VodRemarks,
		VodYear:    item.VodYear,
		VodArea:    item.VodArea,
		VodContent: cleanHTML(item.VodContent),
		Playlists:  playlists,
	}

	a.setDetailCache(cacheKey, detail)
	return detail, nil
}

// TestSourceLatency pings a source and measures round-trip time in milliseconds
func (a *Aggregator) TestSourceLatency(ctx context.Context, src model.Source) int64 {
	recordFailure := func() {
		a.recordSourceFailure(src.ID)
		_ = a.db.UpdateSourceLatency(src.ID, -1, src.TotalResources)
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
	_ = a.db.UpdateSourceLatency(src.ID, latency, totalResources)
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
			log.Printf("[Ping] %s -> %d ms", s.Name, lat)
		}(src)
	}

	wg.Wait()
	return results
}

var (
	reBracketsContent = regexp.MustCompile(`(?i)[(（\[【{][^()（）\[\]【】{}]*(?:20\d\d|19\d\d|4k|1080p|720p|hd|bd|uhd|国语|粤语|中字|字幕|双语|蓝光|抢先|版|腾讯|爱奇艺|优酷|网飞|netflix|未删减)[^()（）\[\]【】{}]*[)）\]】}]`)
	reTags            = regexp.MustCompile(`(?i)(4k|1080p|720p|hd|bd|uhd|超清|高清|蓝光|原画|高码率|60帧|120帧|国语|粤语|中字|中文字幕|双语|原声|抢先版|tc版|ts版|未删减版|完整版|加长版|导演剪辑版|电视剧版|电影版|动画版|剧版|影版)`)
	reYear            = regexp.MustCompile(`\b(19\d\d|20\d\d)\b`)
	rePunct           = regexp.MustCompile(`[\s\p{P}\p{S}]+`)
	reHTMLTags        = regexp.MustCompile(`(?i)<[^>]*>`)

	reSeasonEn     = regexp.MustCompile(`(?i)\b(?:season|s)\s*0*([1-9]\d?)\b`)
	reSeasonCnWord = regexp.MustCompile(`第\s*([一二两三四五六七八九十\d]+)\s*[季部]`)
)

func chineseNumberToInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, true
	}
	switch s {
	case "一":
		return 1, true
	case "二", "两":
		return 2, true
	case "三":
		return 3, true
	case "四":
		return 4, true
	case "五":
		return 5, true
	case "六":
		return 6, true
	case "七":
		return 7, true
	case "八":
		return 8, true
	case "九":
		return 9, true
	case "十":
		return 10, true
	case "十一":
		return 11, true
	case "十二":
		return 12, true
	}
	return 0, false
}

// normalizeSeasonTitle harmonizes variations like "第二季", "第二部", "Season 2", "S02" into "第2季"
func normalizeSeasonTitle(s string) string {
	// 1. English season tags: "Season 2" or "S02" -> "第2季"
	s = reSeasonEn.ReplaceAllString(s, "第${1}季")

	// 2. Chinese season/part tags: "第二季", "第2季", "第二部", "第2部" -> "第2季"
	s = reSeasonCnWord.ReplaceAllStringFunc(s, func(matched string) string {
		sub := reSeasonCnWord.FindStringSubmatch(matched)
		if len(sub) >= 2 {
			if n, ok := chineseNumberToInt(sub[1]); ok {
				return fmt.Sprintf("第%d季", n)
			}
		}
		return matched
	})

	return s
}

func normalizeTitle(t string) string {
	rawClean := strings.ToLower(strings.TrimSpace(t))
	if rawClean == "" {
		return ""
	}

	// 1. Remove bracketed metadata tags like "(2023)", "【4K国语】", "[腾讯版]"
	cleaned := reBracketsContent.ReplaceAllString(rawClean, "")
	// 2. Remove common resolution, language, and version tags
	cleaned = reTags.ReplaceAllString(cleaned, "")
	// 3. Normalize season/part designations so cross-site variations merge cleanly
	cleaned = normalizeSeasonTitle(cleaned)
	// 4. Remove standalone release years like "三体 2023" -> "三体"
	cleaned = reYear.ReplaceAllString(cleaned, "")
	// 5. Remove all punctuation, whitespace, and symbols
	cleaned = rePunct.ReplaceAllString(cleaned, "")

	// Safety fallback: if title was purely a number (e.g. "1917" or "2012") or symbols, preserve basic clean
	if cleaned == "" {
		return rePunct.ReplaceAllString(rawClean, "")
	}
	return cleaned
}

func cleanHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	// Normalize common block break tags to newlines before stripping remaining HTML
	s = strings.ReplaceAll(s, "<p>", "")
	s = strings.ReplaceAll(s, "</p>", "\n")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "</div>", "\n")

	// Strip all remaining HTML tags (like <span>, <font>, <div>, <a>, etc.)
	s = reHTMLTags.ReplaceAllString(s, "")

	// Decode all HTML entities (&nbsp;, &quot;, &amp;, &lt;, &gt;, &#...;, etc.)
	s = html.UnescapeString(s)

	// Clean up carriage returns and collapse multiple empty lines
	s = strings.ReplaceAll(s, "\r", "")
	lines := strings.Split(s, "\n")
	var validLines []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			validLines = append(validLines, l)
		}
	}
	return strings.Join(validLines, "\n\n")
}

// sortSourcesByQuality ranks aggregated sources by responsiveness and stream completeness:
// 1. Responsive sources with measured latency (LatencyMs > 0), sorted ascending by latency (fastest first).
// 2. Untested candidate sources (LatencyMs <= 0).
// 3. Completeness bonus: Sources with "4K", "1080P", "完结", or "全集" in VodRemarks get a priority boost.
func sortSourcesByQuality(sources []model.AggregatedSource) {
	if len(sources) <= 1 {
		return
	}

	getQualityScore := func(s *model.AggregatedSource) int {
		remarks := strings.ToUpper(s.VodRemarks)
		score := 0
		if strings.Contains(remarks, "4K") || strings.Contains(remarks, "2160P") {
			score += 300
		} else if strings.Contains(remarks, "1080P") || strings.Contains(remarks, "HD") || strings.Contains(remarks, "超清") {
			score += 200
		} else if strings.Contains(remarks, "720P") || strings.Contains(remarks, "高清") {
			score += 100
		}
		if strings.Contains(remarks, "完结") || strings.Contains(remarks, "全集") {
			score += 150
		}
		return score
	}

	sort.SliceStable(sources, func(i, j int) bool {
		srcI := &sources[i]
		srcJ := &sources[j]

		hasLatencyI := srcI.LatencyMs > 0
		hasLatencyJ := srcJ.LatencyMs > 0

		if hasLatencyI && !hasLatencyJ {
			return true
		}
		if !hasLatencyI && hasLatencyJ {
			return false
		}

		if hasLatencyI && hasLatencyJ {
			// If latency difference is significant (> 400ms), lower latency wins
			diff := srcI.LatencyMs - srcJ.LatencyMs
			if diff > 400 {
				return false
			}
			if diff < -400 {
				return true
			}
			// If latencies are within 400ms of each other, check quality definition score
			scoreI := getQualityScore(srcI)
			scoreJ := getQualityScore(srcJ)
			if scoreI != scoreJ {
				return scoreI > scoreJ
			}
			return srcI.LatencyMs < srcJ.LatencyMs
		}

		// Both untested: sort by quality definition score
		scoreI := getQualityScore(srcI)
		scoreJ := getQualityScore(srcJ)
		if scoreI != scoreJ {
			return scoreI > scoreJ
		}
		return srcI.SourceName < srcJ.SourceName
	})
}
