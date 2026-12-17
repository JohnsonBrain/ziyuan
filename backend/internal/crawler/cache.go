package crawler

import (
	"log/slog"
	"time"

	"ziyuan-backend/internal/model"
)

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
func (a *Aggregator) isCircuitOpen(source model.Source) bool {
	a.breakerMu.RLock()
	defer a.breakerMu.RUnlock()
	if b, ok := a.breakers[sourceEndpoint{source.ID, source.API}]; ok {
		if b.consecutiveFailures >= 3 && time.Now().Before(b.circuitOpenUntil) {
			return true
		}
	}
	return false
}

// recordSourceSuccess resets consecutive failure counters on successful response
func (a *Aggregator) recordSourceSuccess(source model.Source) {
	a.breakerMu.Lock()
	defer a.breakerMu.Unlock()
	delete(a.breakers, sourceEndpoint{source.ID, source.API})
}

// recordSourceFailure increments failures and trips the circuit breaker for 10 minutes after 3 consecutive failures
func (a *Aggregator) recordSourceFailure(source model.Source) {
	a.breakerMu.Lock()
	defer a.breakerMu.Unlock()
	key := sourceEndpoint{source.ID, source.API}
	b, ok := a.breakers[key]
	if !ok {
		b = &sourceBreaker{}
		a.breakers[key] = b
	}
	b.consecutiveFailures++
	if b.consecutiveFailures >= 3 {
		b.circuitOpenUntil = time.Now().Add(10 * time.Minute)
		slog.Warn("circuit breaker opened for source after consecutive failures", "source_id", source.ID, "failures", b.consecutiveFailures, "cooldown", "10m")
	}
}
