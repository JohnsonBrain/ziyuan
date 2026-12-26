package storage

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

func searchDB(t testing.TB) *DB {
	t.Helper()
	db, err := InitDB(filepath.Join(t.TempDir(), "sources.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestListSearchSources(t *testing.T) {
	db := searchDB(t)
	for _, src := range []model.Source{
		{ID: "off"}, {ID: "down", Enabled: true, TotalResources: 900},
		{ID: "big", Enabled: true, TotalResources: 100}, {ID: "small", Enabled: true},
		{ID: "fast's", Enabled: true, LatencyMs: 10}, {ID: "slow", Enabled: true, LatencyMs: 200},
	} {
		src.API = "https://example.org/" + src.ID
		src.Name = src.ID
		if err := db.AddSource(src); err != nil {
			t.Fatal(err)
		}
		if src.ID == "down" {
			if err := db.UpdateSourceLatency(src, time.Now(), -1, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct{ ids, want []string }{
		{nil, []string{"fast's", "slow", "big", "small", "down"}},
		{[]string{"slow", "missing", "off", "slow", "fast's"}, []string{"slow", "fast's"}},
		{[]string{"off", "missing"}, nil},
	} {
		rows, err := db.ListSearchSources(tc.ids)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, src := range rows {
			if !src.Enabled || src.Name != src.ID || src.API != "https://example.org/"+src.ID {
				t.Fatalf("bad source: %+v", src)
			}
			got = append(got, src.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("ids %v: got %v, want %v", tc.ids, got, tc.want)
		}
	}
}

func BenchmarkSearchSourceLookup(b *testing.B) {
	db := searchDB(b)
	ids := make([]string, 60)
	for i := range ids {
		ids[i] = fmt.Sprintf("source-%02d", i)
		if err := db.AddSource(model.Source{ID: ids[i], Name: ids[i], API: "https://example.org/" + ids[i], Enabled: true}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("individual", func(b *testing.B) {
		for b.Loop() {
			for _, id := range ids {
				if _, err := db.GetSourceByID(id); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("batch", func(b *testing.B) {
		for b.Loop() {
			if rows, err := db.ListSearchSources(ids); err != nil || len(rows) != len(ids) {
				b.Fatalf("got %d sources, err=%v", len(rows), err)
			}
		}
	})
}

func TestSourceStatsOnlyCountEnabledCheckedSources(t *testing.T) {
	db := searchDB(t)
	for id, ms := range map[string]int64{"disabled": 12, "slow": 4500, "fast": 100, "down": -1, "untested": 200} {
		src := model.Source{ID: id, Enabled: id != "disabled", API: "https://example.org/" + id, LatencyMs: ms}
		if err := db.AddSource(src); err != nil {
			t.Fatal(err)
		}
		if id != "untested" {
			if err := db.UpdateSourceLatency(src, time.Now(), ms, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := model.SourceStats{TotalSources: 5, EnabledSources: 4, CheckedSources: 3, OnlineSources: 2, AverageLatencyMs: 2300}
	got, err := db.GetSourceStats()
	if err != nil || got != want {
		t.Fatalf("health: %+v, %v", got, err)
	}
	stats, err := db.GetAdminStats()
	if err != nil || stats.SourceStats != want {
		t.Fatalf("overview: %+v, %v", stats, err)
	}
}
