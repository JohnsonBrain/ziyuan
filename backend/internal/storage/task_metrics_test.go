package storage

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

// TestBatchUpdateTaskMetricsDoesNotChangeStatus verifies the speed ticker cannot revert a
// concurrently paused/failed task back to "downloading" by persisting a stale snapshot.
func TestBatchUpdateTaskMetricsDoesNotChangeStatus(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "task_metrics.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	now := time.Now()
	task := &model.DownloadTask{
		ID:        "metrics-task",
		UserID:    "u1",
		Username:  "alice",
		Title:     "Show",
		Episode:   "EP01",
		FilePath:  filepath.Join("downloads", "alice", "Show", "EP01.mp4"),
		Status:    model.StatusDownloading,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	// Simulate a pause/failure that happens after the ticker captured its snapshot.
	paused, _ := db.GetTaskByID(task.ID)
	paused.Status = model.StatusPaused
	if err := db.SaveTask(paused); err != nil {
		t.Fatalf("SaveTask(paused) failed: %v", err)
	}

	// The stale snapshot still says downloading, with new metrics.
	task.Progress = 55.5
	task.DownloadedSegments = 5
	task.TotalSegments = 10
	task.TotalBytes = 12345
	task.SpeedBytesSec = 999
	if err := db.BatchUpdateTaskMetrics([]*model.DownloadTask{task}); err != nil {
		t.Fatalf("BatchUpdateTaskMetrics failed: %v", err)
	}

	after, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatalf("GetTaskByID failed: %v", err)
	}
	if after.Status != model.StatusPaused {
		t.Fatalf("metrics update reverted status to %q, want paused", after.Status)
	}
	if after.Progress != paused.Progress || after.DownloadedSegments != paused.DownloadedSegments || after.SpeedBytesSec != paused.SpeedBytesSec {
		t.Fatalf("stale metrics replaced the final snapshot: %+v", after)
	}
}

func TestWorkerCannotOverwritePriorityOrRestoreDeletedTask(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "state.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	task := &model.DownloadTask{ID: "active", Status: model.StatusDownloading}
	if err := db.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	if err := db.SetTaskPriority(task.ID, 30); err != nil {
		t.Fatal(err)
	}
	task.Status = model.StatusCompleted
	if err := db.SaveTaskState(task); err != nil {
		t.Fatal(err)
	}
	if saved, err := db.GetTaskByID(task.ID); err != nil || saved.Priority != 30 || saved.Status != task.Status {
		t.Fatalf("unexpected task %+v, %v", saved, err)
	}
	if err := db.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTaskState(task); err != nil {
		t.Fatal(err)
	}
	if remaining, err := db.GetAllTasks(); err != nil || len(remaining) != 0 {
		t.Fatalf("unexpected tasks %+v, %v", remaining, err)
	}
}

func TestSourceLatencyDiscardsOlderProbe(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "sources.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := model.Source{ID: "existing", API: "https://example.org", TotalResources: 12}
	if err := db.AddSource(source); err != nil {
		t.Fatal(err)
	}
	newer := time.Now()
	if err := db.UpdateSourceLatency(source, newer, 145, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateSourceLatency(source, newer.Add(-time.Second), -1, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("obsolete update: %v", err)
	}
	if saved, err := db.GetSourceByID(source.ID); err != nil || saved.LatencyMs != 145 || saved.TotalResources != 12 {
		t.Fatalf("unexpected saved source: %+v %v", saved, err)
	}
}

func TestSourceImportRollbackAndLatency(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "sources.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := model.Source{ID: "existing", Name: "original", API: "https://example.org"}
	if err := db.AddSource(source); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateSourceLatency(source, time.Now(), 145, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`CREATE TRIGGER fail_import BEFORE INSERT ON sources
		WHEN NEW.id = 'bad' BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	source.Name = "changed"
	items := []SourceImport{{Source: source}, {Source: model.Source{ID: "bad"}}}
	if err := db.ImportSources(items); err == nil {
		t.Fatal("expected import to fail")
	}
	if saved, err := db.GetSourceByID(source.ID); err != nil || saved.Name != "original" {
		t.Fatalf("partial import: %+v, %v", saved, err)
	}
	if err := db.ImportSources(items[:1]); err != nil {
		t.Fatal(err)
	}
	if saved, err := db.GetSourceByID(source.ID); err != nil || saved.Name != "changed" || saved.Enabled || saved.LatencyMs != 145 || saved.LastCheckAt.IsZero() {
		t.Fatalf("unexpected imported source: %+v, %v", saved, err)
	}
}

func TestAdminStatsAndBatchRollback(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "stats.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, status := range []model.TaskStatus{model.StatusCompleted, model.StatusDownloading, model.StatusMerging, model.StatusFailed} {
		if err := db.SaveTask(&model.DownloadTask{ID: string(status), Status: status, TotalBytes: 234}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.db.Exec(`CREATE TRIGGER keep_failed BEFORE DELETE ON download_tasks
		WHEN OLD.status = 'failed' BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if count, err := db.BatchDeleteTasks([]string{"completed", "failed"}); err == nil || count != 0 {
		t.Fatalf("unexpected batch result %d, %v", count, err)
	}
	stats, err := db.GetAdminStats()
	if err != nil || stats.TotalTasks != 4 || stats.ActiveTasks != 2 || stats.CompletedTasks != 1 || stats.TotalStorageBytes != 234 {
		t.Fatalf("bad stats after rollback: %+v, %v", stats, err)
	}
	if _, err := db.db.Exec("DROP TABLE sources"); err != nil {
		t.Fatal(err)
	}
	if stats, err := db.GetAdminStats(); err == nil || stats != nil {
		t.Fatal("returned partial statistics despite query failure")
	}
}

func TestWatchHistoryUpdateReturnsStoredID(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "history.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	original := model.WatchHistory{UserID: "viewer", VideoTitle: "show", EpisodeName: "first", Poster: "poster.jpg"}
	update := original
	update.ProgressSeconds = 20
	update.Poster = ""
	if err := db.SaveWatchHistory(&original); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveWatchHistory(&update); err != nil || update.ID != original.ID {
		t.Fatalf("updated ID = %q, want %q, err = %v", update.ID, original.ID, err)
	}
	if update.Poster != "poster.jpg" {
		t.Fatalf("updated poster = %q, want poster.jpg", update.Poster)
	}
	if ok, err := db.DeleteWatchHistory(update.UserID, update.ID); err != nil || !ok {
		t.Fatalf("delete after update failed: %v", err)
	}
}

func TestGetTasksFilteredWithKeyword(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "filtered_test.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	now := time.Now()
	tasks := []*model.DownloadTask{
		{
			ID:        "t1",
			UserID:    "user1",
			Username:  "alice",
			Title:     "甄嬛传",
			Episode:   "第01集",
			Status:    model.StatusCompleted,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "t2",
			UserID:    "user1",
			Username:  "alice",
			Title:     "甄嬛传",
			Episode:   "第02集",
			Status:    model.StatusCompleted,
			CreatedAt: now.Add(time.Second),
			UpdatedAt: now.Add(time.Second),
		},
		{
			ID:        "t3",
			UserID:    "user1",
			Username:  "alice",
			Title:     "狂飙",
			Episode:   "第01集",
			Status:    model.StatusCompleted,
			CreatedAt: now.Add(2 * time.Second),
			UpdatedAt: now.Add(2 * time.Second),
		},
	}

	for _, task := range tasks {
		if err := db.SaveTask(task); err != nil {
			t.Fatalf("SaveTask failed: %v", err)
		}
	}

	// 1. Search with keyword "甄嬛"
	results, total, err := db.GetTasksFiltered("user1", "completed", "甄嬛", 1, 10)
	if err != nil {
		t.Fatalf("GetTasksFiltered failed: %v", err)
	}
	if total != 2 || len(results) != 2 {
		t.Fatalf("expected 2 tasks for '甄嬛', got total=%d, len=%d", total, len(results))
	}

	// 2. Search with keyword "狂飙"
	results, total, err = db.GetTasksFiltered("user1", "completed", "狂飙", 1, 10)
	if err != nil {
		t.Fatalf("GetTasksFiltered failed: %v", err)
	}
	if total != 1 || len(results) != 1 {
		t.Fatalf("expected 1 task for '狂飙', got total=%d, len=%d", total, len(results))
	}

	// 3. Search with non-matching keyword
	results, total, err = db.GetTasksFiltered("user1", "completed", "流浪地球", 1, 10)
	if err != nil {
		t.Fatalf("GetTasksFiltered failed: %v", err)
	}
	if total != 0 || len(results) != 0 {
		t.Fatalf("expected 0 tasks for '流浪地球', got total=%d, len=%d", total, len(results))
	}
}
