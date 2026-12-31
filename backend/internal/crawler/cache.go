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

func makeCacheRoom[T any](entries map[string]T, key string, capacity int, now time.Time, expiry func(T) time.Time) {
	if len(entries) < capacity {
		return
	}
	if _, exists := entries[key]; exists {
		return
	}
	var oldest string
	var earliest time.Time
	for k, entry := range entries {
		end := expiry(entry)
		if !now.Before(end) {
			delete(entries, k)
		} else if earliest.IsZero() || end.Before(earliest) {
			oldest, earliest = k, end
		}
	}
	if len(entries) >= capacity {
		delete(entries, oldest)
	}
}

func (a *Aggregator) setDetailCache(key string, detail *model.VideoDetail) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	makeCacheRoom(a.detailCache, key, maxDetailCacheEntries, now, func(e detailCacheEntry) time.Time { return e.staleUntil })
	a.detailCache[key] = detailCacheEntry{
		detail:     detail,
		expires:    now.Add(10 * time.Minute),
		staleUntil: now.Add(40 * time.Minute),
	}
}

func (a *Aggregator) setCache(key string, results []model.AggregatedVideo) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	makeCacheRoom(a.cache, key, maxCacheEntries, now, func(e cacheEntry) time.Time { return e.expires })
	a.cache[key] = cacheEntry{
		results: results,
		expires: now.Add(5 * time.Minute),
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
