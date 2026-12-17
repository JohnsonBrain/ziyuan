package crawler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/model"
)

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

	var targetSources []model.Source
	var err error

	if len(sourceIDs) > 0 {
		for _, id := range sourceIDs {
			src, err := a.db.GetSourceByID(id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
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
			if !a.isCircuitOpen(s) {
				healthySources = append(healthySources, s)
			}
		}
		if len(targetSources) > 0 && len(healthySources) == 0 {
			return nil, fmt.Errorf("所有已启用的采集源暂时不可用，请稍后重试")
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
		ok     bool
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
					a.recordSourceFailure(s)
				}
				resultChan <- searchResult{source: s, items: nil}
				return
			}
			a.recordSourceSuccess(s)
			resultChan <- searchResult{source: s, items: items, ok: true}
		}(src)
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

	if successes == 0 {
		return nil, fmt.Errorf("所有采集源请求失败，请稍后重试")
	}
	if len(results) == 0 && successes < totalSources {
		return results, nil
	}
	a.setCache(cacheKey, results)

	return results, nil
}
