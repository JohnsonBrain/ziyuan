package storage

import (
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

// TestTaskRelativePathPersistsAcrossDownloadRootChange verifies the fix for completed
// videos becoming unreachable after the admin changes the download directory:
// relative_path must be persisted once, stay stable when downloadDir changes, and be
// resolvable for the owning user (but not other users).
func TestTaskRelativePathPersistsAcrossDownloadRootChange(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "relative_path.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	oldRoot := t.TempDir()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings failed: %v", err)
	}
	settings.DownloadDir = oldRoot
	if err := db.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	absFile := filepath.Join(oldRoot, "alice", "三体", "三体 - 第01集.mp4")
	now := time.Now()
	task := &model.DownloadTask{
		ID:        "rel-task-1",
		UserID:    "alice-id",
		Username:  "alice",
		Title:     "三体",
		Episode:   "第01集",
		FilePath:  absFile,
		Status:    model.StatusCompleted,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}
	if task.RelativePath != "alice/三体/三体 - 第01集.mp4" {
		t.Fatalf("unexpected computed relative path: %q", task.RelativePath)
	}

	// Re-read: the persisted value must be returned directly.
	stored, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatalf("GetTaskByID failed: %v", err)
	}
	if stored.RelativePath != task.RelativePath {
		t.Fatalf("relative path not persisted: got %q, want %q", stored.RelativePath, task.RelativePath)
	}

	// Change the download root: the stored relative path must remain unchanged.
	newRoot := t.TempDir()
	settings, _ = db.GetSettings()
	settings.DownloadDir = newRoot
	if err := db.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings (new root) failed: %v", err)
	}

	afterMove, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatalf("GetTaskByID after root change failed: %v", err)
	}
	if afterMove.RelativePath != "alice/三体/三体 - 第01集.mp4" {
		t.Fatalf("relative path drifted after download root change: %q", afterMove.RelativePath)
	}

	// The media handler resolves the task from the stable relative path and serves the
	// absolute file recorded on it.
	found, err := db.FindTaskByStoredRelativePath(afterMove.RelativePath, "alice-id")
	if err != nil || found == nil {
		t.Fatalf("expected to resolve owned task by relative path, err=%v", err)
	}
	if found.FilePath != absFile {
		t.Fatalf("expected recorded absolute path %q, got %q", absFile, found.FilePath)
	}

	if other, err := db.FindTaskByStoredRelativePath(afterMove.RelativePath, "bob-id"); err == nil && other != nil {
		t.Fatalf("other user must not resolve the task by relative path")
	}

	// Ownership check must succeed for the owner and fail for another user.
	owned, err := db.IsTaskFileOwnedByUser(afterMove.RelativePath, "alice-id")
	if err != nil || !owned {
		t.Fatalf("expected owned=true for owner, got owned=%v err=%v", owned, err)
	}
	notOwned, err := db.IsTaskFileOwnedByUser(afterMove.RelativePath, "bob-id")
	if err != nil || notOwned {
		t.Fatalf("expected owned=false for other user, got owned=%v err=%v", notOwned, err)
	}
}
