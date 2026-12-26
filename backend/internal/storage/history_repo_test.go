package storage

import (
	"fmt"
	"path/filepath"
	"testing"

	"ziyuan-backend/internal/model"
)

func TestEpisodeHistoryMatch(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "history.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, item := range []model.WatchHistory{
		{UserID: "a", VideoTitle: "Show", EpisodeName: "01"},
		{UserID: "a", VideoTitle: "Show", EpisodeName: "第一集"},
		{UserID: "b", VideoTitle: "Show", EpisodeName: "EP1"},
		{UserID: "a", VideoTitle: "Other", EpisodeName: "EP1"},
	} {
		if err := db.SaveWatchHistory(&item); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"01", "EP1"} {
		got, err := db.GetVideoWatchHistory("a", "Show", name)
		if err != nil || len(got) != 1 || extractEpisodeNumber(got[0].EpisodeName) != 1 || got[0].UserID != "a" || got[0].VideoTitle != "Show" {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
	}
}

func BenchmarkWatchHistory(b *testing.B) {
	db, err := InitDB(filepath.Join(b.TempDir(), "history.db"), "")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	item := model.WatchHistory{UserID: "viewer", VideoTitle: "Show", Poster: "poster.jpg"}
	for i := 1; i <= 150; i++ {
		entry := item
		entry.EpisodeName = fmt.Sprintf("第%d集", i)
		if err := db.SaveWatchHistory(&entry); err != nil {
			b.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, episode string
		count         int
	}{{"all", "", 150}, {"exact", "第75集", 1}} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				rows, err := db.GetVideoWatchHistory(item.UserID, item.VideoTitle, tc.episode)
				if err != nil || len(rows) != tc.count {
					b.Fatalf("rows %d, err %v", len(rows), err)
				}
			}
		})
	}
	b.Run("update", func(b *testing.B) {
		for b.Loop() {
			entry := item
			entry.EpisodeName = "第75集"
			if err := db.SaveWatchHistory(&entry); err != nil {
				b.Fatal(err)
			}
		}
	})
}
