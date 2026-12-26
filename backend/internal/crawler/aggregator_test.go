package crawler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (m mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m(req)
}

func TestNormalizeTitle(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"狂飙 (2023)", "狂飙"},
		{"狂飙 4K", "狂飙"},
		{"狂飙 [国语版]", "狂飙"},
		{"狂飙【超清】", "狂飙"},
		{"三体 2023", "三体"},
		{"1917", "1917"},
		{"庆余年 第二季", "庆余年第2季"},
		{"庆余年 第2季", "庆余年第2季"},
		{"庆余年 第二部", "庆余年第2季"},
		{"庆余年 Season 2", "庆余年第2季"},
		{"庆余年 S02", "庆余年第2季"},
		{"怪奇物语 第一季", "怪奇物语第1季"},
		{"天下第一", "天下第一"},
	}

	for _, tc := range tests {
		got := normalizeTitle(tc.input)
		if got != tc.expected {
			t.Errorf("normalizeTitle(%q) = %q, expected %q", tc.input, got, tc.expected)
		}
	}
}

func TestSourceDeduplication(t *testing.T) {
	// Setup mock CMS servers
	cmsResp := model.CMSResponse{
		Code: 1,
		Msg:  "数据成功",
		Page: 1,
		List: []model.CMSVodItem{
			{
				VodID:      101,
				VodName:    "繁花",
				VodRemarks: "全30集",
				TypeName:   "电视剧",
			},
			// Duplicate item from same CMS response
			{
				VodID:      101,
				VodName:    "繁花 4K",
				VodRemarks: "全30集",
				TypeName:   "电视剧",
			},
			// Another item from same CMS with different ID but same remarks
			{
				VodID:      102,
				VodName:    "繁花 [国语]",
				VodRemarks: "全30集",
				TypeName:   "电视剧",
			},
		},
	}

	mockBytes, _ := json.Marshal(cmsResp)

	// Initialize test storage
	dbPath := filepath.Join(t.TempDir(), "test_crawler.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Add test sources: one primary and one mirror with the same name
	source1 := model.Source{
		ID:      "s1",
		Name:    "测试资源站",
		API:     "http://mock.cms.internal/api.php/provide/vod",
		APIType: "json",
		Enabled: true,
	}
	source2 := model.Source{
		ID:      "s2",
		Name:    "测试资源站", // duplicate name mirror
		API:     "http://mock2.cms.internal/api.php/provide/vod",
		APIType: "json",
		Enabled: true,
	}
	_ = db.AddSource(source1)
	_ = db.AddSource(source2)

	agg := NewAggregator(db)
	agg.client.Transport = mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(mockBytes)),
			Header:     make(http.Header),
		}, nil
	})
	results, err := agg.SearchSources(context.Background(), "繁花", 1, []string{"s1", "s2"})
	if err != nil {
		t.Fatalf("SearchSources failed: %v", err)
	}

	if len(results) == 0 {
		t.Fatalf("Expected at least 1 aggregated video, got 0")
	}

	video := results[0]
	// Should only have 1 source entry due to deduplication, instead of 6 duplicate entries
	if len(video.Sources) != 1 {
		t.Fatalf("Expected 1 deduplicated source for video %q, got %d: %+v", video.Title, len(video.Sources), video.Sources)
	}

	if video.Sources[0].SourceName != "测试资源站" || video.Sources[0].VodRemarks != "全30集" {
		t.Errorf("Unexpected source data: %+v", video.Sources[0])
	}
}

func TestUpgradedMirrorKeepsItsOwnMetadata(t *testing.T) {
	groups := make(map[string]*model.AggregatedVideo)
	var order []string
	mergeVodItemIntoAggregated(groups, &order, model.Source{ID: "first", Name: "mirror", LatencyMs: 900},
		model.CMSVodItem{VodID: 1, VodName: "show", VodTime: "old"})
	video := mergeVodItemIntoAggregated(groups, &order, model.Source{ID: "second", Name: "mirror", LatencyMs: 50},
		model.CMSVodItem{VodID: 2, VodName: "show", VodTime: "new", VodRemarks: "高清"})
	if len(video.Sources) != 1 {
		t.Fatalf("duplicate sources: %+v", video.Sources)
	}
	source := video.Sources[0]
	if source.SourceID != "second" || source.VodID != 2 || source.LatencyMs != 50 || source.VodTime != "new" {
		t.Fatalf("stale mirror metadata: %+v", source)
	}
}

func TestParseXMLCMSResponse(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0" encoding="utf-8"?>
<rss version="5.1">
  <list page="1" pagecount="1" pagesize="20" recordcount="1">
    <video>
      <last>2024-05-01 12:00:00</last>
      <id>99988</id>
      <tid>2</tid>
      <name><![CDATA[庆余年第二季]]></name>
      <type>国产剧</type>
      <pic>https://img.example.com/pic.jpg</pic>
      <lang>汉语普通话</lang>
      <area>中国大陆</area>
      <year>2024</year>
      <state>更新至36集</state>
      <note><![CDATA[全36集]]></note>
      <actor><![CDATA[张若昀,李沁,陈道明]]></actor>
      <director><![CDATA[孙皓]]></director>
      <dl>
        <dd flag="m3u8"><![CDATA[第01集$https://cdn.example.com/01.m3u8#第02集$https://cdn.example.com/02.m3u8]]></dd>
      </dl>
      <des><![CDATA[该剧讲述了范闲在经历生死考验后重返京都的故事。]]></des>
    </video>
  </list>
</rss>`)

	resp, err := ParseXMLCMSResponse(xmlData)
	if err != nil {
		t.Fatalf("ParseXMLCMSResponse failed: %v", err)
	}

	if len(resp.List) != 1 {
		t.Fatalf("expected 1 item, got %d", len(resp.List))
	}

	item := resp.List[0]
	if item.VodName != "庆余年第二季" {
		t.Errorf("expected name '庆余年第二季', got %q", item.VodName)
	}
	if item.VodRemarks != "全36集" {
		t.Errorf("expected remarks '全36集', got %q", item.VodRemarks)
	}
	if item.VodPlayFrom != "m3u8" {
		t.Errorf("expected play from 'm3u8', got %q", item.VodPlayFrom)
	}

	playlists := ParsePlaylists(item.VodPlayFrom, item.VodPlayURL)
	if len(playlists) != 1 || len(playlists[0].Episodes) != 2 {
		t.Fatalf("expected 1 playlist with 2 episodes, got %+v", playlists)
	}
	if playlists[0].Episodes[0].Name != "第01集" || playlists[0].Episodes[0].URL != "https://cdn.example.com/01.m3u8" {
		t.Errorf("episode 0 mismatch: %+v", playlists[0].Episodes[0])
	}
}

func TestVideoDetail_StaleWhileRevalidate(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := storage.InitDB(filepath.Join(tmpDir, "test.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	agg := NewAggregator(db)

	cacheKey := `detail:0:"src1":100`
	cachedDetail := &model.VideoDetail{
		VodID:   100,
		VodName: "繁花",
	}

	// Prime cache with an entry whose fresh TTL expired 2 minutes ago, but is within 30-minute stale grace window
	agg.mu.Lock()
	agg.detailCache[cacheKey] = detailCacheEntry{
		detail:     cachedDetail,
		expires:    time.Now().Add(-2 * time.Minute),
		staleUntil: time.Now().Add(25 * time.Minute),
	}
	agg.mu.Unlock()

	ctx := context.Background()
	detail, err := agg.GetVideoDetail(ctx, "src1", 100)
	if err != nil {
		t.Fatalf("GetVideoDetail failed: %v", err)
	}

	if detail == nil || detail.VodName != "繁花" {
		t.Fatalf("expected stale detail '繁花', got %+v", detail)
	}
}

func TestSortSourcesByQuality(t *testing.T) {
	sources := []model.AggregatedSource{
		{SourceName: "慢速源", LatencyMs: 1800, VodRemarks: "HD"},
		{SourceName: "未测速高清源", LatencyMs: 0, VodRemarks: "4K全集"},
		{SourceName: "极速标清源", LatencyMs: 95, VodRemarks: "正片"},
		{SourceName: "极速4K优质源", LatencyMs: 120, VodRemarks: "4K超清"},
	}

	sortSourcesByQuality(sources)

	// Since 95ms and 120ms are within 400ms diff, the 4K quality score boost should rank "极速4K优质源" first!
	if sources[0].SourceName != "极速4K优质源" {
		t.Errorf("expected first source to be '极速4K优质源', got %q", sources[0].SourceName)
	}
	if sources[1].SourceName != "极速标清源" {
		t.Errorf("expected second source to be '极速标清源', got %q", sources[1].SourceName)
	}
	// Measured sources (LatencyMs > 0) must precede untested sources (LatencyMs <= 0)
	if sources[2].SourceName != "慢速源" {
		t.Errorf("expected third source to be '慢速源', got %q", sources[2].SourceName)
	}
	if sources[3].SourceName != "未测速高清源" {
		t.Errorf("expected fourth source to be '未测速高清源', got %q", sources[3].SourceName)
	}
}

func TestSearchSourcesStream(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_stream.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	source := model.Source{
		ID:      "stream_src1",
		Name:    "流式采集源",
		API:     "http://mock.stream.internal/api.php/provide/vod",
		APIType: "json",
		Enabled: true,
	}
	_ = db.AddSource(source)

	cmsResp := model.CMSResponse{
		Code: 1,
		Msg:  "success",
		Page: 1,
		List: []model.CMSVodItem{
			{
				VodID:      888,
				VodName:    "流浪地球",
				VodRemarks: "4K原盘",
				TypeName:   "电影",
				VodYear:    "2019",
			},
		},
	}
	mockBytes, _ := json.Marshal(cmsResp)

	agg := NewAggregator(db)
	agg.client = &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(mockBytes)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		}),
	}

	var streamBatches []StreamBatchEvent
	ctx := context.Background()
	results, err := agg.SearchSourcesStream(ctx, "流浪地球", 1, []string{"stream_src1"}, func(ev StreamBatchEvent) {
		streamBatches = append(streamBatches, ev)
	})

	if err != nil {
		t.Fatalf("SearchSourcesStream failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 aggregated result, got %d", len(results))
	}
	if len(streamBatches) == 0 {
		t.Fatalf("expected at least 1 stream batch event callback, got 0")
	}
	if streamBatches[0].SourceName != "流式采集源" {
		t.Errorf("expected batch source '流式采集源', got %s", streamBatches[0].SourceName)
	}
	t.Log("Successfully verified SearchSourcesStream progressive event dispatch")
}

func TestSearchTracksSourceChangesAndRecovery(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "sources.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := model.Source{ID: "one", Name: "one", API: "https://example.com", Enabled: true}
	if err := db.AddSource(source); err != nil {
		t.Fatal(err)
	}
	agg := NewAggregator(db)
	status := http.StatusServiceUnavailable
	agg.client.Transport = mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		body := `{"code":1,"list":[{"vod_name":"example","vod_id":1}]}`
		return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewBufferString(body))}, nil
	})
	ctx := context.Background()
	if _, err := agg.SearchSources(ctx, "example", 1, nil); err == nil {
		t.Fatal("reported upstream failure as an empty result")
	}
	if _, err := agg.GetVideoDetail(ctx, "one", 1); err == nil {
		t.Fatal("accepted detail from an error response")
	}
	status = http.StatusOK
	if results, err := agg.SearchSources(ctx, "example", 1, nil); err != nil || len(results) != 1 {
		t.Fatalf("recovery failed: %v, %v", results, err)
	}
	if _, err := agg.GetVideoDetail(ctx, "one", 1); err != nil {
		t.Fatal(err)
	}
	if count, err := db.BatchToggleSources([]string{"one", "missing", "one"}, false); err != nil || count != 1 {
		t.Fatalf("disabled %d sources, err = %v", count, err)
	}
	if results, err := agg.SearchSourcesStream(ctx, "example", 1, nil, nil); err != nil || len(results) != 0 {
		t.Fatalf("disabled source in stream: %v, %v", results, err)
	}
	if _, err := agg.GetVideoDetail(ctx, "one", 1); err == nil {
		t.Fatal("returned cached detail for disabled source")
	}
}

func TestCMSResponsesDistinguishFailuresFromEmptySearch(t *testing.T) {
	aggregator := NewAggregator(nil)
	source := model.Source{API: "https://example.org/api"}
	for _, test := range []struct {
		name  string
		body  string
		valid bool
	}{
		{"missing list", `{"error":"busy"}`, false},
		{"rejected", `{"code":0,"list":[]}`, false},
		{"null code", `{"code":null,"list":[]}`, false},
		{"trailing data", `{"list":[]}{"list":[]}`, false},
		{"null list", `{"code":1,"list":null}`, false},
		{"invalid rows", `{"list":[{}]}`, false},
		{"invalid ID", `{"list":[{"vod_id":{},"vod_name":"show"}]}`, false},
		{"oversized", `{"list":[]}` + strings.Repeat(" ", 8*1024*1024), false},
		{"empty JSON", `{"code":"200","list":[]}`, true},
		{"empty RSS", `<rss><list recordcount="0"/></rss>`, true},
		{"empty root", `<root><list recordcount="0"/></root>`, true},
		{"missing XML rows", `<rss><list recordcount="5"/></rss>`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			aggregator.client.Transport = mockRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})
			items, err := aggregator.searchSingleSource(context.Background(), source, "show", 1)
			if (err == nil) != test.valid || len(items) != 0 {
				t.Fatalf("items = %v, err = %v", items, err)
			}
		})
	}
}

func TestSearchCooldownOnlyAppliesToFailedEndpoint(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "cooldown.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := model.Source{ID: "same", API: "https://example.org/old", Enabled: true}
	if err := db.AddSource(source); err != nil {
		t.Fatal(err)
	}
	aggregator := NewAggregator(db)
	aggregator.client.Transport = mockRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/old" {
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}
		body := `{"code":"1","list":[{"vod_id":1,"vod_name":"show"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for attempt := range 4 {
		if _, err := aggregator.SearchSources(context.Background(), "show", 1, nil); err == nil {
			t.Errorf("no sources available on attempt %d, got success", attempt+1)
		}
	}
	source.API = "https://example.org/new"
	if err := db.ImportSources([]storage.SourceImport{{Source: source}}); err != nil {
		t.Fatal(err)
	}
	results, err := aggregator.SearchSourcesStream(context.Background(), "show", 1, nil, nil)
	if err != nil || len(results) != 1 {
		t.Fatalf("replacement endpoint skipped: %v, %v", results, err)
	}
}

func TestDetailRequiresSuccessfulResponseWithRequestedVideo(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "details.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.AddSource(model.Source{ID: "one", API: "https://example.org/", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	aggregator := NewAggregator(db)
	responses := []string{
		`{"code":0,"list":[{"vod_id":2,"vod_name":"unavailable"}]}`,
		`{"code":1,"list":[{"vod_id":1,"vod_name":"another"}]}`,
		`{"code":1,"list":[{"vod_id":1,"vod_name":"another"},{"vod_id":2,"vod_name":"requested"}]}`,
		`{"code":1,"list":[{"vod_id":1000000,"vod_name":"large ID"}]}`,
		`{"code":1,"list":[{"vod_id":9007199254740993,"vod_name":"exact ID"}]}`,
	}
	aggregator.client.Transport = mockRoundTripper(func(*http.Request) (*http.Response, error) {
		body := responses[0]
		responses = responses[1:]
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for range 2 {
		if detail, err := aggregator.GetVideoDetail(context.Background(), "one", "2"); err == nil {
			t.Fatalf("accepted invalid detail: %+v", detail)
		}
	}
	detail, err := aggregator.GetVideoDetail(context.Background(), "one", "2")
	if err != nil || detail.VodName != "requested" {
		t.Fatalf("wrong detail: %+v, %v", detail, err)
	}
	detail, err = aggregator.GetVideoDetail(context.Background(), "one", "1000000")
	if err != nil || detail.VodName != "large ID" {
		t.Fatalf("large numeric ID failed to match: %+v, %v", detail, err)
	}
	detail, err = aggregator.GetVideoDetail(context.Background(), "one", "9007199254740993")
	if err != nil || detail.VodID != "9007199254740993" {
		t.Fatalf("unsafe JavaScript integer must be sent as a string: %+v, %v", detail, err)
	}
}

func TestSingleFlight_PanicRecovery(t *testing.T) {
	sf := NewSingleFlight()
	key := "panic-key"

	_, err := sf.Do(key, func() (any, error) {
		panic("simulated scraper crash")
	})

	if err == nil {
		t.Fatalf("expected error from singleflight panic recovery, got nil")
	}

	// Verify that the key is cleared and subsequent calls do not deadlock
	val, err := sf.Do(key, func() (any, error) {
		return "recovered", nil
	})

	if err != nil {
		t.Fatalf("expected subsequent call to succeed, got %v", err)
	}
	if val != "recovered" {
		t.Errorf("expected val 'recovered', got %v", val)
	}
}

func TestSearchStartsFastSourcesFirstAndStopsQueueOnCancel(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "queue.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const count = searchWorkers + 5
	for i := count; i > 0; i-- {
		id := fmt.Sprint(i)
		if err := db.AddSource(model.Source{ID: id, API: "https://example.org/" + id, Enabled: true, LatencyMs: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	agg := NewAggregator(db)
	started := make(chan string, count)
	agg.client.Transport = mockRoundTripper(func(r *http.Request) (*http.Response, error) {
		started <- r.URL.Path
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := agg.SearchSourcesStream(ctx, "test", 1, nil, nil)
		done <- err
	}()
	seen := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for range searchWorkers {
		select {
		case path := <-started:
			seen[path] = true
		case <-deadline:
			t.Fatal("workers did not start")
		}
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	for i := 1; i <= searchWorkers; i++ {
		if !seen[fmt.Sprintf("/%d", i)] {
			t.Errorf("source %d skipped in first wave", i)
		}
	}
	if len(started) != 0 || len(agg.breakers) != 0 {
		t.Fatal("cancellation started queued sources or counted as a failure")
	}
}

func TestStreamDeduplicatesBatchAndPreservesRankedSources(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "stream.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, name := range []string{"slow", "fast"} {
		if err := db.AddSource(model.Source{ID: name, Name: name, API: "https://example.org/" + name, Enabled: true, LatencyMs: int64(900 - i*800)}); err != nil {
			t.Fatal(err)
		}
	}
	agg := NewAggregator(db)
	release := make(chan struct{})
	agg.client.Transport = mockRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/fast" {
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		body := `{"code":1,"list":[{"vod_id":1,"vod_name":"三体前传"},{"vod_id":2,"vod_name":"三体"},{"vod_id":2,"vod_name":"三体 4K","vod_remarks":"全集","vod_pic":"poster"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	var batches []StreamBatchEvent
	results, err := agg.SearchSourcesStream(t.Context(), "三体", 1, nil, func(ev StreamBatchEvent) {
		batches = append(batches, ev)
		if len(batches) == 1 {
			close(release)
		}
	})
	if err != nil || len(results) != 2 || len(batches) != 2 || len(batches[0].Items) != 2 || len(batches[1].Items) != 2 {
		t.Fatalf("batches: %+v, results: %+v, err: %v", batches, results, err)
	}
	first := batches[0].Items[1]
	if first.Title != "三体" || first.Poster != "poster" || len(first.Sources) != 1 || first.Sources[0].SourceID != "slow" || first.Sources[0].VodRemarks != "全集" {
		t.Fatalf("incomplete or mutated first batch: %+v", first)
	}
	if results[0].Title != "三体" || len(results[0].Sources) != 2 || results[0].Sources[0].SourceID != "fast" || !reflect.DeepEqual(batches[1].Items[1], results[0]) {
		t.Fatalf("wrong final ranking: %+v", results)
	}
	var cached StreamBatchEvent
	_, err = agg.SearchSourcesStream(t.Context(), "三体", 1, nil, func(ev StreamBatchEvent) { cached = ev })
	if err != nil || !reflect.DeepEqual(cached.Items, results) {
		t.Fatalf("cache mismatch: %+v, %v", cached, err)
	}
}
