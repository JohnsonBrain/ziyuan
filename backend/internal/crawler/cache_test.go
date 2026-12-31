package crawler

import (
	"strconv"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

func TestFullCacheRefreshAndEviction(t *testing.T) {
	a := NewAggregator(nil)
	now := time.Now()
	for i := range maxDetailCacheEntries {
		expiry := now.Add(time.Hour + time.Duration(i)*time.Second)
		key := strconv.Itoa(i)
		a.detailCache[key] = detailCacheEntry{expires: now.Add(-time.Minute), staleUntil: expiry}
		if i < maxCacheEntries {
			a.cache[key] = cacheEntry{expires: expiry}
		}
	}
	a.setCache("1", []model.AggregatedVideo{{Title: "updated"}})
	a.setDetailCache("1", &model.VideoDetail{VodName: "updated"})
	if len(a.cache) != maxCacheEntries || len(a.detailCache) != maxDetailCacheEntries {
		t.Fatalf("refresh evicted unrelated entries: search=%d, detail=%d", len(a.cache), len(a.detailCache))
	}
	if a.cache["1"].results[0].Title != "updated" || a.detailCache["1"].detail.VodName != "updated" {
		t.Fatal("refresh did not update existing entries")
	}
	// Refreshed entries now expire before the hour-long test entries.
	a.setCache("new", nil)
	a.setDetailCache("new", nil)
	if _, found := a.cache["1"]; found || len(a.cache) != maxCacheEntries {
		t.Fatal("search cache did not evict the earliest expiry")
	}
	if _, found := a.detailCache["1"]; found || len(a.detailCache) != maxDetailCacheEntries {
		t.Fatal("detail cache did not respect the stale window")
	}
	a.cache["2"] = cacheEntry{}
	a.cache["3"] = cacheEntry{}
	a.setCache("another", nil)
	if len(a.cache) != maxCacheEntries-1 {
		t.Fatal("expected only the two expired entries to be removed")
	}
}

func BenchmarkFullDetailCacheRefresh(b *testing.B) {
	a := NewAggregator(nil)
	for i := range maxDetailCacheEntries {
		a.setDetailCache(strconv.Itoa(i), nil)
	}
	for b.Loop() {
		a.detailCache["0"] = detailCacheEntry{staleUntil: time.Now().Add(time.Minute)}
		a.setDetailCache("0", nil)
	}
}
