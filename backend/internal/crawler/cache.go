package crawler

import (
	"log/slog"
	"time"

	"ziyuan-backend/internal/model"
)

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
		slog.Warn("circuit breaker opened for source after consecutive failures", "source_id", sourceID, "failures", b.consecutiveFailures, "cooldown", "10m")
	}
}
