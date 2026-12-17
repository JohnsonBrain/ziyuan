package crawler

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

func TestSourceLatencyRequiresCMSList(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "sources.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	agg := NewAggregator(db)
	for _, test := range []struct {
		name   string
		status int
		body   string
		online bool
		total  int
	}{
		{"html", 200, "<html>blocked</html>", false, 42},
		{"invalid", 200, `{"error":"blocked"}`, false, 42},
		{"denied", 200, `{"code":0,"list":[],"total":100}`, false, 42},
		{"null-code", 200, `{"code":null,"list":[]}`, false, 42},
		{"invalid-id", 200, `{"list":[{"vod_id":{},"vod_name":"show"}]}`, false, 42},
		{"mixed", 200, `{"list":[{},{"vod_id":1000000}],"total":2}`, true, 2},
		{"redirect", 302, `{"list":[]}`, false, 42},
		{"truncated", 200, `{"list":[`, false, 42},
		{"empty", 200, `{"code":1,"list":[],"total":0}`, true, 0},
		{"json", 200, "\xef\xbb\xbf" + `{"code":"1","list":[{"vod_id":1}],"total":"123"}`, true, 123},
		{"xml", 200, `<rss><list recordcount="78"><video><id>1</id></video></list></rss>`, true, 78},
		{"empty-xml", 200, `<rss><list recordcount="0"/></rss>`, true, 0},
		{"invalid-xml", 200, `<rss><list recordcount="123"/></rss>`, false, 42},
		{"invalid-xml-video", 200, `<rss><list><video/></list></rss>`, false, 42},
	} {
		t.Run(test.name, func(t *testing.T) {
			src := model.Source{ID: test.name, API: "https://example.org/" + test.name, TotalResources: 42}
			if err := db.AddSource(src); err != nil {
				t.Fatal(err)
			}
			agg.client.Transport = mockRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})
			latency := agg.TestSourceLatency(context.Background(), src)
			stored, err := db.GetSourceByID(src.ID)
			if err != nil || stored.LastCheckAt.IsZero() || stored.LatencyMs != latency || stored.TotalResources != test.total ||
				(test.online && latency <= 0) || (!test.online && latency != -1) {
				t.Fatalf("latency=%d stored=%+v err=%v", latency, stored, err)
			}
		})
	}
}

func TestSourceLatencySkipsObsoleteResults(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "sources.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := model.Source{ID: "source", API: "https://example.org/old", TotalResources: 42}
	if err := db.AddSource(src); err != nil {
		t.Fatal(err)
	}
	agg := NewAggregator(db)
	agg.client.Transport = mockRoundTripper(func(*http.Request) (*http.Response, error) {
		replacement := model.Source{ID: src.ID, API: "https://example.org/new", TotalResources: 55}
		if err := db.ImportSources([]storage.SourceImport{{Source: replacement}}); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"list":[],"total":100}`))}, nil
	})
	if results := agg.TestAllSources(context.Background()); len(results) != 0 {
		t.Errorf("stale results: %v", results)
	}
	stored, err := db.GetSourceByID(src.ID)
	if err != nil || !stored.LastCheckAt.IsZero() || stored.TotalResources != 55 {
		t.Fatalf("old result overwrote replacement: %+v %v", stored, err)
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	agg.TestSourceLatency(expired, *stored)
	if saved, err := db.GetSourceByID(src.ID); err != nil || !saved.LastCheckAt.IsZero() {
		t.Fatalf("expired request changed health: %+v %v", saved, err)
	}
}
