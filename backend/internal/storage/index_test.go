package storage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

func TestDBSchemaIndexes(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Verify indexes exist
	rows, err := db.db.Query("SELECT name FROM sqlite_master WHERE type='index'")
	if err != nil {
		t.Fatalf("query indexes failed: %v", err)
	}
	defer rows.Close()

	indexMap := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			indexMap[name] = true
		}
	}

	expected := []string{
		"idx_tasks_user_status",
		"idx_tasks_user_created",
		"idx_tasks_title",
		"idx_tasks_user_title_ep",
		"idx_sources_latency",
	}

	for _, exp := range expected {
		if !indexMap[exp] {
			t.Errorf("expected index %q not found in database", exp)
		}
	}
	t.Log("Successfully verified all compound indexes created in SQLite")

	// Test Settings persistence for maxDownloadSpeedMB
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings failed: %v", err)
	}
	if settings.MaxDownloadSpeedMB != 0 {
		t.Errorf("expected default MaxDownloadSpeedMB 0, got %f", settings.MaxDownloadSpeedMB)
	}

	settings.MaxDownloadSpeedMB = 5.5
	if err := db.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	reloaded, err := db.GetSettings()
	if err != nil {
		t.Fatalf("reloaded GetSettings failed: %v", err)
	}
	if reloaded.MaxDownloadSpeedMB != 5.5 {
		t.Errorf("expected MaxDownloadSpeedMB 5.5, got %f", reloaded.MaxDownloadSpeedMB)
	}
	t.Log("Successfully verified maxDownloadSpeedMB settings persistence")
}

func TestGetActiveTaskDeduplication(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_dedup.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Initially no active task exists
	found, err := db.GetActiveTaskByUserTitleEpisode("user_1", "庆余年", "第01集")
	if err == nil && found != nil {
		t.Fatalf("expected nil active task initially, got %v", found)
	}

	// Insert a pending task
	now := time.Now()
	task1 := &model.DownloadTask{
		ID:        "task-1",
		UserID:    "user_1",
		Username:  "tester",
		Title:     "庆余年",
		Episode:   "第01集",
		FilePath:  filepath.Join(t.TempDir(), "test.mp4"),
		Status:    model.StatusPending,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.SaveTask(task1); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	// Query active task should return task1
	found, err = db.GetActiveTaskByUserTitleEpisode("user_1", "庆余年", "第01集")
	if err != nil || found == nil {
		t.Fatalf("expected to find active task1, err: %v", err)
	}
	if found.ID != "task-1" {
		t.Errorf("expected task-1, got %s", found.ID)
	}

	// Query different user should not find it
	foundDiffUser, err := db.GetActiveTaskByUserTitleEpisode("user_2", "庆余年", "第01集")
	if err == nil && foundDiffUser != nil {
		t.Fatalf("different user should not find user_1's active task")
	}

	// Mark task1 completed
	task1.Status = model.StatusCompleted
	if err := db.SaveTask(task1); err != nil {
		t.Fatalf("SaveTask status update failed: %v", err)
	}

	// Now it should not be considered active
	foundCompleted, err := db.GetActiveTaskByUserTitleEpisode("user_1", "庆余年", "第01集")
	if err == nil && foundCompleted != nil {
		t.Fatalf("completed task should not be returned as active task")
	}
	t.Log("Successfully verified GetActiveTaskByUserTitleEpisode behavior")
}

func TestActiveTasksByEpisode(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "episodes.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	var tasks []*model.DownloadTask
	for i, row := range []struct {
		user, title, ep string
		status          model.TaskStatus
	}{
		{"u", "show", "01", model.StatusPending},
		{"u", "show", "01", model.StatusDownloading},
		{"u", "show", "01", model.StatusCompleted},
		{"u", "show", "02", model.StatusFailed},
		{"u", "show", "03", model.StatusPaused},
		{"u", "show", "04", model.StatusPending},
		{"u", "show", "番外'?", model.StatusMerging},
		{"other", "show", "01", model.StatusPending},
		{"u", "other", "01", model.StatusPending},
	} {
		tasks = append(tasks, &model.DownloadTask{ID: fmt.Sprint(i), UserID: row.user, Title: row.title, Episode: row.ep, Status: row.status, CreatedAt: now.Add(time.Duration(i) * time.Second)})
	}
	if err := db.BatchSaveTasks(tasks); err != nil {
		t.Fatal(err)
	}
	got, err := db.ActiveTasksByEpisode("u", "show", []string{"01", "02", "03", "番外'?", "01"})
	if err != nil || len(got) != 2 || got["01"] == nil || got["01"].ID != "1" || got["番外'?"] == nil || got["番外'?"].ID != "6" {
		t.Fatalf("unexpected active episodes: %v, %v", got, err)
	}
}

func BenchmarkActiveEpisodeLookup(b *testing.B) {
	db, err := InitDB(filepath.Join(b.TempDir(), "lookup.db"), "")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	var names []string
	var tasks []*model.DownloadTask
	for i := range 150 {
		name := fmt.Sprintf("第%d集", i+1)
		names = append(names, name)
		tasks = append(tasks, &model.DownloadTask{ID: name, UserID: "u", Title: "show", Episode: name, Status: model.StatusPending})
	}
	if err := db.BatchSaveTasks(tasks); err != nil {
		b.Fatal(err)
	}
	b.Run("individual", func(b *testing.B) {
		for b.Loop() {
			for _, ep := range names {
				if _, err := db.GetActiveTaskByUserTitleEpisode("u", "show", ep); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("batch", func(b *testing.B) {
		for b.Loop() {
			if result, err := db.ActiveTasksByEpisode("u", "show", names); err != nil || len(result) != len(names) {
				b.Fatalf("lookup: %d, %v", len(result), err)
			}
		}
	})
}

func TestComputeTaskRelativePath(t *testing.T) {
	baseDir := filepath.Join("C:", "downloads")

	// Case 1: Empty path
	if rel := computeTaskRelativePath("", baseDir); rel != "" {
		t.Errorf("expected empty string for empty path, got %q", rel)
	}
	if rel := computeTaskRelativePath("   ", baseDir); rel != "" {
		t.Errorf("expected empty string for whitespace path, got %q", rel)
	}

	// Case 2: Subdirectory relative path
	filePath := filepath.Join(baseDir, "user1", "seriesA", "ep01.mp4")
	expected := "user1/seriesA/ep01.mp4"
	if rel := computeTaskRelativePath(filePath, baseDir); rel != expected {
		t.Errorf("expected %q, got %q", expected, rel)
	}

	// Case 3: Outside baseDir fallback to Base
	outsidePath := filepath.Join("D:", "other", "ep02.mp4")
	if rel := computeTaskRelativePath(outsidePath, baseDir); rel != "ep02.mp4" {
		t.Errorf("expected ep02.mp4 fallback, got %q", rel)
	}
	t.Log("Successfully verified computeTaskRelativePath safety and normalization")
}

func TestWatchHistoryLRU(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_lru.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	userID := "test_user_lru"
	// Insert 155 entries
	for i := 1; i <= 155; i++ {
		h := &model.WatchHistory{
			UserID:          userID,
			VideoTitle:      "测试剧集",
			EpisodeName:     fmt.Sprintf("第%03d集", i),
			SourceName:      "测试源",
			ProgressSeconds: float64(i * 10),
			DurationSeconds: 1200,
		}
		if err := db.SaveWatchHistory(h); err != nil {
			t.Fatalf("SaveWatchHistory(%d) failed: %v", i, err)
		}
	}

	// Query count directly from watch_history table
	var count int
	err = db.db.QueryRow("SELECT COUNT(*) FROM watch_history WHERE user_id = ?", userID).Scan(&count)
	if err != nil {
		t.Fatalf("QueryRow failed: %v", err)
	}
	if count > 150 {
		t.Errorf("expected watch_history count <= 150 after LRU eviction, got %d", count)
	}
	t.Logf("Successfully verified WatchHistory LRU eviction: count=%d (capped at 150)", count)
}

func TestDBSchemaMigrationFromOldVersion(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// 1. Simulate an old database created by an earlier version of the app
	// Old schema: download_tasks without auto_merge_batch_id
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("failed to open raw sqlite: %v", err)
	}
	_, err = rawDB.Exec(`CREATE TABLE download_tasks (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		episode TEXT NOT NULL,
		source_name TEXT NOT NULL,
		source_url TEXT NOT NULL,
		file_path TEXT NOT NULL,
		temp_dir TEXT NOT NULL,
		status TEXT NOT NULL,
		total_segments INTEGER DEFAULT 0,
		downloaded_segments INTEGER DEFAULT 0,
		total_bytes INTEGER DEFAULT 0,
		speed_bytes_sec INTEGER DEFAULT 0,
		progress REAL DEFAULT 0.0,
		error_msg TEXT,
		created_at DATETIME,
		updated_at DATETIME
	);`)
	if err != nil {
		rawDB.Close()
		t.Fatalf("failed to create legacy table: %v", err)
	}
	rawDB.Close()

	// 2. Initialize DB using ziyuan InitDB, which runs createTables & migrations
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed on legacy database: %v", err)
	}
	defer db.Close()

	// 3. Verify that auto_merge_batch_id column and idx_tasks_auto_merge index now exist
	var hasBatchID int
	err = db.db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('download_tasks') WHERE name = 'auto_merge_batch_id'").Scan(&hasBatchID)
	if err != nil || hasBatchID != 1 {
		t.Errorf("auto_merge_batch_id column was not properly migrated into legacy table: %v", err)
	}

	var hasIndex int
	err = db.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_tasks_auto_merge'").Scan(&hasIndex)
	if err != nil || hasIndex != 1 {
		t.Errorf("idx_tasks_auto_merge index was not properly created: %v", err)
	}

	t.Log("Successfully verified backward compatibility migration on legacy database")
}

func TestClaimAutoMergeBatch(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_claim.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	batchID := "amb_test_12345"
	task1 := &model.DownloadTask{
		ID:               "t1",
		UserID:           "u1",
		Title:            "Test Drama",
		Episode:          "EP01",
		Status:           model.StatusCompleted,
		AutoMergeBatchID: batchID,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}
	task2 := &model.DownloadTask{
		ID:               "t2",
		UserID:           "u1",
		Title:            "Test Drama",
		Episode:          "EP02",
		Status:           model.StatusCompleted,
		AutoMergeBatchID: batchID,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := db.SaveTask(task1); err != nil {
		t.Fatalf("failed to save task 1: %v", err)
	}
	if err := db.SaveTask(task2); err != nil {
		t.Fatalf("failed to save task 2: %v", err)
	}

	// Concurrent claim test: 5 goroutines competing to claim the same batch
	var wg sync.WaitGroup
	var claimSuccessCount int32
	var claimResults [][]string
	var mu sync.Mutex

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids, claimed, claimErr := db.ClaimAutoMergeBatch(batchID, "u1", "Test Drama")
			if claimErr != nil {
				t.Errorf("unexpected error on claim: %v", claimErr)
				return
			}
			if claimed {
				atomic.AddInt32(&claimSuccessCount, 1)
				mu.Lock()
				claimResults = append(claimResults, ids)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if claimSuccessCount != 1 {
		t.Fatalf("expected exactly 1 claim winner, got %d", claimSuccessCount)
	}
	if len(claimResults) != 1 || len(claimResults[0]) != 2 {
		t.Fatalf("expected 2 tasks claimed by winner, got %v", claimResults)
	}

	// Subsequent claim must yield claimed=false
	ids, claimed, err := db.ClaimAutoMergeBatch(batchID, "u1", "Test Drama")
	if err != nil || claimed || len(ids) > 0 {
		t.Fatalf("subsequent claim should return false, got claimed=%v, err=%v", claimed, err)
	}

	t.Log("Successfully verified atomic ClaimAutoMergeBatch prevents duplicate merges")
}

func TestClaimAutoMergeBatch_NaturalOrderAndFileOwnership(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_order.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	batchID := "amb_order_test"
	now := time.Now()

	// Insert in non-chronological episode order: 第10集, 第01集, 第2集 with same timestamp
	tasks := []*model.DownloadTask{
		{ID: "t_10", UserID: "u1", Title: "Show", Episode: "第10集", Status: model.StatusCompleted, AutoMergeBatchID: batchID, CreatedAt: now, UpdatedAt: now, RelativePath: "u1/Show/Show - 第10集.mp4", FilePath: "/downloads/u1/Show/Show - 第10集.mp4"},
		{ID: "t_01", UserID: "u1", Title: "Show", Episode: "第01集", Status: model.StatusCompleted, AutoMergeBatchID: batchID, CreatedAt: now, UpdatedAt: now, RelativePath: "u1/Show/Show - 第01集.mp4", FilePath: "/downloads/u1/Show/Show - 第01集.mp4"},
		{ID: "t_02", UserID: "u1", Title: "Show", Episode: "第2集", Status: model.StatusCompleted, AutoMergeBatchID: batchID, CreatedAt: now, UpdatedAt: now, RelativePath: "u1/Show/Show - 第2集.mp4", FilePath: "/downloads/u1/Show/Show - 第2集.mp4"},
	}

	for _, task := range tasks {
		if err := db.SaveTask(task); err != nil {
			t.Fatalf("SaveTask failed: %v", err)
		}
	}

	claimedIDs, claimed, err := db.ClaimAutoMergeBatch(batchID, "u1", "Show")
	if err != nil || !claimed {
		t.Fatalf("ClaimAutoMergeBatch failed: claimed=%v, err=%v", claimed, err)
	}

	expectedOrder := []string{"t_01", "t_02", "t_10"}
	if len(claimedIDs) != 3 || claimedIDs[0] != expectedOrder[0] || claimedIDs[1] != expectedOrder[1] || claimedIDs[2] != expectedOrder[2] {
		t.Fatalf("expected natural episode order %v, got %v", expectedOrder, claimedIDs)
	}

	// Test IsTaskFileOwnedByUser with underscores and wildcards
	taskUnderscore := &model.DownloadTask{
		ID:           "t_under",
		UserID:       "u1",
		Title:        "Drama_Special",
		Episode:      "EP_01",
		Status:       model.StatusCompleted,
		RelativePath: "u1/Drama_Special/Drama_Special - EP_01.mp4",
		FilePath:     "/downloads/u1/Drama_Special/Drama_Special - EP_01.mp4",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := db.SaveTask(taskUnderscore); err != nil {
		t.Fatalf("SaveTask with underscore failed: %v", err)
	}

	owned, err := db.IsTaskFileOwnedByUser("u1/Drama_Special/Drama_Special - EP_01.mp4", "u1")
	if err != nil || !owned {
		t.Fatalf("expected owned=true, got owned=%v, err=%v", owned, err)
	}

	ownedOther, err := db.IsTaskFileOwnedByUser("u1/Drama_Special/Drama_Special - EP_01.mp4", "u2")
	if err != nil || ownedOther {
		t.Fatalf("expected owned=false for other user, got owned=%v, err=%v", ownedOther, err)
	}

	t.Log("Successfully verified natural ordering and file ownership verification with wildcards")
}

func TestCleanOldWatchHistoryAndVacuum(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_gc.db")
	db, err := InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Insert an old history item (120 days ago)
	oldTime := time.Now().AddDate(0, 0, -120)
	_, err = db.db.Exec(`
		INSERT INTO watch_history (id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, updated_at)
		VALUES ('hist_old', 'user1', 'Old Movie', 'Ep 1', 'CMS1', 120, 3600, ?)`, oldTime)
	if err != nil {
		t.Fatalf("insert old history failed: %v", err)
	}

	// Insert a recent history item (2 days ago)
	recentTime := time.Now().AddDate(0, 0, -2)
	_, err = db.db.Exec(`
		INSERT INTO watch_history (id, user_id, video_title, episode_name, source_name, progress_seconds, duration_seconds, updated_at)
		VALUES ('hist_recent', 'user1', 'Recent Movie', 'Ep 1', 'CMS1', 300, 3600, ?)`, recentTime)
	if err != nil {
		t.Fatalf("insert recent history failed: %v", err)
	}

	// Run CleanOldWatchHistory with 90 days threshold
	deleted, err := db.CleanOldWatchHistory(90)
	if err != nil {
		t.Fatalf("CleanOldWatchHistory failed: %v", err)
	}
	if deleted != 1 {
		t.Errorf("expected 1 record deleted, got %d", deleted)
	}

	// Verify old item is gone, recent item remains
	history, err := db.GetWatchHistory("user1", 10)
	if err != nil {
		t.Fatalf("GetWatchHistory failed: %v", err)
	}
	if len(history) != 1 || history[0].ID != "hist_recent" {
		t.Errorf("expected only hist_recent to remain, got %v", history)
	}

	// Verify VacuumDB runs cleanly
	vacRes, err := db.VacuumDB()
	if err != nil {
		t.Fatalf("VacuumDB failed: %v", err)
	}
	if vacRes == nil || vacRes.SizeAfterFormat == "" {
		t.Errorf("unexpected vacuum result: %+v", vacRes)
	}

	t.Logf("Successfully verified CleanOldWatchHistory and VacuumDB: before=%s, after=%s, freed=%s",
		vacRes.SizeBeforeFormat, vacRes.SizeAfterFormat, vacRes.FreedFormat)
}
