package storage

import (
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

// TestUsernameCaseInsensitiveUniqueness verifies that usernames differing only by case
// cannot both exist. On Windows they would otherwise share the same download directory.
func TestUsernameCaseInsensitiveUniqueness(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "user_case.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	first := &model.User{ID: "user-alice", Username: "Alice", PasswordHash: "x", Role: model.RoleUser, Status: 1}
	if err := db.CreateUser(first); err != nil {
		t.Fatalf("CreateUser(Alice) failed: %v", err)
	}

	duplicate := &model.User{ID: "user-alice-lower", Username: "alice", PasswordHash: "x", Role: model.RoleUser, Status: 1}
	if err := db.CreateUser(duplicate); err == nil {
		t.Fatalf("expected case-insensitive duplicate username to be rejected")
	}

	found, err := db.GetUserByUsername("ALICE")
	if err != nil || found == nil {
		t.Fatalf("expected case-insensitive lookup to find Alice, err=%v", err)
	}
	if found.ID != first.ID {
		t.Fatalf("unexpected user returned: %s", found.ID)
	}
}

// TestRelativePathOwnershipIsCaseSensitive ensures the media handler cannot authorize a
// path whose case differs from the recorded task path (a Windows directory alias).
func TestRelativePathOwnershipIsCaseSensitive(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "owner_case.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	now := time.Now()
	task := &model.DownloadTask{
		ID:           "task-case",
		UserID:       "user-alice",
		Username:     "Alice",
		Title:        "Show",
		Episode:      "EP01",
		Status:       model.StatusCompleted,
		RelativePath: "Alice/Show/Show - EP01.mp4",
		FilePath:     filepath.Join("downloads", "Alice", "Show", "Show - EP01.mp4"),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	owned, err := db.IsTaskFileOwnedByUser("Alice/Show/Show - EP01.mp4", "user-alice")
	if err != nil || !owned {
		t.Fatalf("expected exact path to be owned, got owned=%v err=%v", owned, err)
	}
	notOwned, err := db.IsTaskFileOwnedByUser("alice/Show/Show - EP01.mp4", "user-alice")
	if err != nil || notOwned {
		t.Fatalf("expected case-variant path not to be owned, got owned=%v err=%v", notOwned, err)
	}
}
