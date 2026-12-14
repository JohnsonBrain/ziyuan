package downloader

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

func newAuditManager(t *testing.T) (*Manager, *storage.DB) {
	t.Helper()
	tmpDir := t.TempDir()
	db, err := storage.InitDB(filepath.Join(tmpDir, "audit5.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return NewManager(db), db
}

func saveAuditTask(t *testing.T, db *storage.DB, id string, status model.TaskStatus) {
	t.Helper()
	task := &model.DownloadTask{
		ID:        id,
		UserID:    "u1",
		Title:     "测试剧集",
		Episode:   "第01集",
		SourceURL: "https://example.com/a.m3u8",
		FilePath:  filepath.Join(t.TempDir(), "ep1.mp4"),
		Status:    status,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}
}

// PauseTask used to return nil for completed/failed tasks, so the UI toasted "已暂停"
// and BatchPause counted tasks that were never paused.
func TestPauseTaskRejectsNonPausableStatus(t *testing.T) {
	mgr, db := newAuditManager(t)

	saveAuditTask(t, db, "done-task", model.StatusCompleted)
	if err := mgr.PauseTask("done-task"); err == nil {
		t.Fatalf("expected an error when pausing a completed task, got nil")
	}
	if task, _ := db.GetTaskByID("done-task"); task == nil || task.Status != model.StatusCompleted {
		t.Fatalf("completed task status must stay completed, got %+v", task)
	}

	saveAuditTask(t, db, "failed-task", model.StatusFailed)
	if err := mgr.PauseTask("failed-task"); err == nil {
		t.Fatalf("expected an error when pausing a failed task, got nil")
	}

	// Idempotent pause of an already paused task still succeeds.
	saveAuditTask(t, db, "paused-task", model.StatusPaused)
	if err := mgr.PauseTask("paused-task"); err != nil {
		t.Fatalf("pausing an already paused task must be a no-op success, got %v", err)
	}

	// A pending task is genuinely pausable.
	saveAuditTask(t, db, "pending-task", model.StatusPending)
	if err := mgr.PauseTask("pending-task"); err != nil {
		t.Fatalf("pausing a pending task failed: %v", err)
	}
	if task, _ := db.GetTaskByID("pending-task"); task == nil || task.Status != model.StatusPaused {
		t.Fatalf("pending task should be paused, got %+v", task)
	}
}

// StartTask is called from a scheduler snapshot; a pause that landed in between must win.
func TestStartTaskSkipsTaskPausedMeanwhile(t *testing.T) {
	mgr, db := newAuditManager(t)

	saveAuditTask(t, db, "paused-mid-flight", model.StatusPaused)
	err := mgr.StartTask("paused-mid-flight")
	if err == nil || !strings.Contains(err.Error(), "跳过本次启动") {
		t.Fatalf("expected StartTask to refuse a paused task, got %v", err)
	}
	if mgr.GetActiveTaskCount() != 0 {
		t.Fatalf("no task should be active, got %d", mgr.GetActiveTaskCount())
	}
	if task, _ := db.GetTaskByID("paused-mid-flight"); task == nil || task.Status != model.StatusPaused {
		t.Fatalf("paused task must not be flipped to downloading, got %+v", task)
	}
}

func TestMergeSegmentsRejectsIncompleteSegmentSet(t *testing.T) {
	base := t.TempDir()
	tempDir := filepath.Join(base, "segments")
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	for _, name := range []string{"00001.ts", "00002.ts"} {
		if err := os.WriteFile(filepath.Join(tempDir, name), bytes.Repeat([]byte("A"), 1024), 0644); err != nil {
			t.Fatalf("WriteFile %s failed: %v", name, err)
		}
	}

	m := NewMerger(false, "")
	outPath := filepath.Join(base, "ep1.mp4")
	if _, err := m.MergeSegments(context.Background(), tempDir, outPath, 3); err == nil || !strings.Contains(err.Error(), "segment count mismatch") {
		t.Fatalf("expected a segment count mismatch error, got %v", err)
	}
	if _, err := os.Stat(tempDir); err != nil {
		t.Fatalf("temp dir must be preserved when the merge is refused: %v", err)
	}

	merged, err := m.MergeSegments(context.Background(), tempDir, outPath, 2)
	if err != nil {
		t.Fatalf("merge with the expected segment count failed: %v", err)
	}
	if !strings.HasSuffix(merged, ".ts") {
		t.Fatalf("expected the binary-concat .ts output, got %q", merged)
	}
	if fi, err := os.Stat(merged); err != nil || fi.Size() != 2048 {
		t.Fatalf("expected a 2048-byte output, got %v (err=%v)", fi, err)
	}
}
