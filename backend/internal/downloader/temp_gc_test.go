package downloader

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

func TestTempCleanupMatchesStatsAndProtectsReferencedFolders(t *testing.T) {
	root := t.TempDir()
	db, err := storage.InitDB(filepath.Join(root, "temp.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = root
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(root, ".temp")
	for _, name := range []string{"old-name", "failed", "done", "orphan", "working", "merge_recent", "merge_old"} {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "part"), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(filepath.Join(base, "merge_old"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := db.BatchSaveTasks([]*model.DownloadTask{
		{ID: "paused", Status: model.StatusPaused, TempDir: filepath.Join(base, "old-name")},
		{ID: "failed", Status: model.StatusFailed},
		{ID: "done", Status: model.StatusCompleted},
	}); err != nil {
		t.Fatal(err)
	}
	mgr := &Manager{db: db, activeTasks: map[string]*activeTask{
		"running": {task: &model.DownloadTask{Status: model.StatusDownloading, TempDir: filepath.Join(base, "working")}},
	}}
	stats, err := mgr.GetTempStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFolders != 7 || stats.TotalBytes != 28 || stats.OrphanedFolders != 3 || stats.OrphanedBytes != 12 {
		t.Errorf("unexpected stats: %+v", stats)
	}
	count, size, _, err := mgr.CleanTempDirs(false)
	if err != nil || count != 3 || size != 12 {
		t.Errorf("orphan cleanup: %d folders, %d bytes, %v", count, size, err)
	}
	for _, name := range []string{"old-name", "failed", "working", "merge_recent"} {
		if _, err := os.Stat(filepath.Join(base, name, "part")); err != nil {
			t.Error(err)
		}
	}
	count, size, _, err = mgr.CleanTempDirs(true)
	if err != nil || count != 3 || size != 12 {
		t.Errorf("inactive cleanup: %d folders, %d bytes, %v", count, size, err)
	}
	if _, err := os.Stat(filepath.Join(base, "working", "part")); err != nil {
		t.Error(err)
	}
}

func TestTempCleanupRespectsMergeReferencesAndLookupFailures(t *testing.T) {
	root := t.TempDir()
	db, err := storage.InitDB(filepath.Join(root, "reopen.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = root
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".temp", "merge_archive")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTask(&model.DownloadTask{ID: "keep", SourceURL: "example", Status: model.StatusPaused, TempDir: dir}); err != nil {
		t.Fatal(err)
	}
	m := &Manager{db: db}
	m.recoverInterruptedTasks()
	if n, _, _, err := m.CleanTempDirs(false); err != nil || n != 0 {
		t.Fatalf("cleared referenced merge folder: %d %v", n, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if n, _, _, err := m.CleanTempDirs(false); err == nil || n != 0 {
		t.Fatalf("expected lookup failure before cleanup: %d %v", n, err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}
