package storage

import (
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
