package crawler

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ziyuan-backend/internal/model"
)

const searchWorkers = 28

// SearchSourcesStream searches sources concurrently and streams progressive results as each source responds
func (a *Aggregator) SearchSourcesStream(
	ctx context.Context,
	keyword string,
	page int,
	sourceIDs []string,
	onBatch func(event StreamBatchEvent),
) ([]model.AggregatedVideo, error) {
	return a.searchStream(ctx, keyword, page, sourceIDs, a.searchKey(keyword, page, sourceIDs), onBatch)
}

func (a *Aggregator) searchStream(ctx context.Context, keyword string, page int, sourceIDs []string, cacheKey string, onBatch func(StreamBatchEvent)) ([]model.AggregatedVideo, error) {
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

	targetSources, err := a.db.ListSearchSources(sourceIDs)
	if err != nil {
		return nil, err
	}
	if len(sourceIDs) == 0 {
		// Circuit Breaker: filter out sources currently in circuit breaker cooldown first
		healthySources := targetSources[:0]
		for _, s := range targetSources {
			if !a.isCircuitOpen(s) {
				healthySources = append(healthySources, s)
				if len(healthySources) == 60 {
					break
				}
			}
		}
		if len(targetSources) > 0 && len(healthySources) == 0 {
			return nil, fmt.Errorf("所有已启用的采集源暂时不可用，请稍后重试")
		}
		targetSources = healthySources
	}

	if len(targetSources) == 0 {
		return []model.AggregatedVideo{}, nil
	}

	totalSources := len(targetSources)
	fetchCtx, fetchCancel := context.WithTimeout(ctx, 6800*time.Millisecond)
	defer fetchCancel()

	// Queue first so later sources cannot take a slot ahead of higher-priority ones.
	jobs := make(chan model.Source, totalSources)
	for _, src := range targetSources {
		jobs <- src
	}
	close(jobs)
	resultChan := make(chan searchResult, totalSources)
	var wg sync.WaitGroup
	for range min(searchWorkers, totalSources) {
		wg.Go(func() {
			for src := range jobs {
				if fetchCtx.Err() != nil {
					return
				}
				resultChan <- a.fetchSearchSource(fetchCtx, src, keyword, page)
			}
		})
	}

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	groupMap := make(map[string]*model.AggregatedVideo)
	var order []string
	var finishedCount int
	var successes int

	for res := range resultChan {
		finishedCount++
		if res.ok {
			successes++
		}
		// A source may list several versions of the same title. Publish only
		// the final snapshot of each group, in first-seen order.
		var touched []*model.AggregatedVideo
		seen := make(map[*model.AggregatedVideo]bool)
		for _, item := range res.items {
			agg := mergeVodItemIntoAggregated(groupMap, &order, res.source, item)
			if onBatch != nil && agg != nil && !seen[agg] {
				seen[agg] = true
				touched = append(touched, agg)
			}
		}

		if onBatch != nil && (len(touched) > 0 || finishedCount == totalSources) {
			batchVideos := make([]model.AggregatedVideo, len(touched))
			for i, agg := range touched {
				batchVideos[i] = *agg
				batchVideos[i].Sources = slices.Clone(agg.Sources)
				sortSourcesByQuality(batchVideos[i].Sources)
			}
			onBatch(StreamBatchEvent{
				SourceName:      res.source.Name,
				FinishedSources: finishedCount,
				TotalSources:    totalSources,
				Items:           batchVideos,
			})
		}
	}

	// Smart relevance scoring: exact title match > prefix match > contains match > popularity
	cleanKw := strings.ToLower(strings.TrimSpace(keyword))
	keywordLength := utf8.RuneCountInString(cleanKw)
	type rankedVideo struct {
		video *model.AggregatedVideo
		score int
	}
	ranked := make([]rankedVideo, len(order))
	for i, key := range order {
		video := groupMap[key]
		title := strings.ToLower(video.Title)
		score := len(video.Sources) * 10
		if title == cleanKw {
			score += 2000
		} else if strings.HasPrefix(title, cleanKw) {
			score += 1000
		} else if strings.Contains(title, cleanKw) {
			score += 500
		}
		// Penalty for long noisy titles that dilute keyword relevance
		diff := utf8.RuneCountInString(title) - keywordLength
		if diff > 0 {
			score -= min(200, diff*5)
		}
		ranked[i] = rankedVideo{video, score}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	results := make([]model.AggregatedVideo, len(ranked))
	for i, item := range ranked {
		sortSourcesByQuality(item.video.Sources)
		results[i] = *item.video
	}

	if fetchCtx.Err() != nil {
		// The global deadline (or the client going away) cut the fan-out short, so this
		// result set is still missing whichever sources had not answered yet. Caching it
		// for 5 minutes made those sources look permanently empty for every user.
		if len(results) == 0 {
			return nil, fetchCtx.Err()
		}
		return results, nil
	}

	if successes == 0 {
		return nil, fmt.Errorf("所有采集源请求失败，请稍后重试")
	}
	if len(results) == 0 && successes < totalSources {
		return results, nil
	}
	a.setCache(cacheKey, results)

	return results, nil
}

type searchResult struct {
	source model.Source
	items  []model.CMSVodItem
	ok     bool
}

func (a *Aggregator) fetchSearchSource(fetchCtx context.Context, s model.Source, keyword string, page int) searchResult {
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
			a.recordSourceFailure(s)
		}
		return searchResult{source: s}
	}
	a.recordSourceSuccess(s)
	return searchResult{source: s, items: items, ok: true}
}
