package storage

import (
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

// TestRestoreAutoMergeBatchID verifies that a failed auto-merge can put the claim back,
// otherwise ClaimAutoMergeBatch would permanently clear the batch and it could never retry.
func TestRestoreAutoMergeBatchID(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "auto_merge_restore.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	batchID := "amb_restore_test"
	now := time.Now()
	for i, ep := range []string{"第01集", "第02集"} {
		task := &model.DownloadTask{
			ID:               "task-restore-" + ep,
			UserID:           "u1",
			Username:         "alice",
			Title:            "Show",
			Episode:          ep,
			Status:           model.StatusCompleted,
			AutoMergeBatchID: batchID,
			CreatedAt:        now.Add(time.Duration(i) * time.Millisecond),
			UpdatedAt:        now,
		}
		if err := db.SaveTask(task); err != nil {
			t.Fatalf("SaveTask failed: %v", err)
		}
	}

	// Another user who learns this batch id must not be able to claim it.
	if crossIDs, crossClaimed, crossErr := db.ClaimAutoMergeBatch(batchID, "u2"); crossErr != nil || crossClaimed || len(crossIDs) > 0 {
		t.Fatalf("cross-user claim must fail: claimed=%v ids=%v err=%v", crossClaimed, crossIDs, crossErr)
	}

	ids, claimed, err := db.ClaimAutoMergeBatch(batchID, "u1")
	if err != nil || !claimed || len(ids) != 2 {
		t.Fatalf("ClaimAutoMergeBatch failed: claimed=%v ids=%v err=%v", claimed, ids, err)
	}

	remaining, err := db.GetTasksByAutoMergeBatchID(batchID)
	if err != nil {
		t.Fatalf("GetTasksByAutoMergeBatchID failed: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected claim to clear batch IDs, got %d", len(remaining))
	}

	if err := db.RestoreAutoMergeBatchID(batchID, ids); err != nil {
		t.Fatalf("RestoreAutoMergeBatchID failed: %v", err)
	}
	restored, err := db.GetTasksByAutoMergeBatchID(batchID)
	if err != nil {
		t.Fatalf("GetTasksByAutoMergeBatchID after restore failed: %v", err)
	}
	if len(restored) != 2 {
		t.Fatalf("expected 2 restored tasks, got %d", len(restored))
	}
}
