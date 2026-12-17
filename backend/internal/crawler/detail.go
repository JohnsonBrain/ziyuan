package crawler

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"ziyuan-backend/internal/model"
)

// Employs a Stale-While-Revalidate (SWR) cache strategy:
// 1. Fresh (<10m): Returns cached detail instantly.
// 2. Stale (10m~40m): Returns cached detail immediately for sub-millisecond response, while triggering a background revalidation.
// 3. Expired / Miss: Performs synchronous singleflight fetch.
func (a *Aggregator) GetVideoDetail(ctx context.Context, sourceID string, vodID any) (*model.VideoDetail, error) {
	cacheKey := fmt.Sprintf("detail:%d:%q:%v", a.db.SourceRevision(), sourceID, vodID)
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
	if !src.Enabled {
		return nil, fmt.Errorf("采集源已停用")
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
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http status %d", resp.StatusCode)
	}

	videos, err := readCMSVideos(resp.Body)
	if err != nil {
		return nil, err
	}
	requestedID := fmt.Sprint(vodID)
	index := slices.IndexFunc(videos, func(video model.CMSVodItem) bool {
		return fmt.Sprint(video.VodID) == requestedID
	})
	if index < 0 {
		return nil, fmt.Errorf("video not found in source")
	}

	item := videos[index]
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
