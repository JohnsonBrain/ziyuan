package downloader

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

func TestStartupDispatchesPersistedPendingTask(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKS", "true")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("existing queued media"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	db, err := storage.InitDB(filepath.Join(dir, "queue.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = dir
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	task := &model.DownloadTask{ID: "queued", SourceURL: srv.URL + "/movie.mp4", Status: model.StatusPending, FilePath: filepath.Join(dir, "movie.mp4")}
	if err := db.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(db)
	defer mgr.Shutdown()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		current, err := db.GetTaskByID(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == model.StatusCompleted {
			return
		}
		if current.Status == model.StatusFailed {
			t.Fatal(current.ErrorMsg)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("persisted task did not complete after startup")
}

func TestQueueSkipsLongCooldownPrefixAndWakesForRetry(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_NETWORKS", "true")
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests <- request.URL.Path
		_, _ = writer.Write([]byte("media"))
	}))
	defer server.Close()
	manager, db := newAuditManager(t)
	defer manager.Shutdown()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.MaxConcurrentTasks = 2
	settings.DownloadDir = t.TempDir()
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	var tasks []*model.DownloadTask
	for index := range 61 {
		id := fmt.Sprintf("episode-%02d.mp4", index)
		tasks = append(tasks, &model.DownloadTask{ID: id, Status: model.StatusPending, Priority: 61 - index,
			SourceURL: server.URL + "/" + id, FilePath: filepath.Join(settings.DownloadDir, id)})
	}
	if err := db.BatchSaveTasks(tasks); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	for _, task := range tasks[:60] {
		manager.retryWaitUntil[task.ID] = time.Now().Add(time.Hour)
	}
	manager.retryWaitUntil[tasks[0].ID] = time.Now().Add(500 * time.Millisecond)
	manager.mu.Unlock()
	manager.TriggerSchedule()
	for _, want := range []string{"/episode-60.mp4", "/episode-00.mp4"} {
		select {
		case got := <-requests:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("never started %s", want)
		}
	}
}

func TestConcurrentCreationReservesPathsAcrossBatches(t *testing.T) {
	mgr, db := newAuditManager(t)
	t.Cleanup(mgr.Shutdown)
	mgr.mu.Lock()
	mgr.closing = true
	mgr.mu.Unlock()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = t.TempDir()
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	results := make(chan *model.DownloadTask, 2)
	for range 2 {
		go func() {
			task, err := mgr.CreateTask("show", " A/B ", "one", "http://example.com/a.mp4", "u", "user")
			if err != nil {
				t.Error(err)
			}
			results <- task
		}()
	}
	a, b := <-results, <-results
	if a == nil || b == nil || a.ID != b.ID {
		t.Fatalf("duplicate task: %v %v", a, b)
	}
	second, err := mgr.CreateTask("show", "A:B", "two", "http://example.com/b.m3u8", "u", "user")
	if err != nil {
		t.Fatal(err)
	}
	if a.FilePath == second.FilePath {
		t.Fatal("distinct episodes share an output")
	}
	// Existing installations can contain independently owned files with the same stem.
	sibling := a.FilePath[:len(a.FilePath)-len(filepath.Ext(a.FilePath))] + ".mkv"
	if err := os.WriteFile(sibling, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteTask(a.ID, true); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(sibling); err != nil || string(data) != "keep" {
		t.Fatalf("sibling changed: %v", err)
	}
}

func TestCompletedTaskKeepsExactOutput(t *testing.T) {
	mgr, db := newAuditManager(t)
	defer mgr.Shutdown()
	saveAuditTask(t, db, "finished", model.StatusCompleted)
	task, err := db.GetTaskByID("finished")
	if err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(filepath.Dir(task.FilePath), "ep1.mkv")
	if err := os.WriteFile(sibling, []byte("independent recording"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr.recoverInterruptedTasks()
	if _, _, err := mgr.findTaskVideoFile(task); err == nil {
		t.Fatal("accepted a different file for merging")
	}
	if mgr.BatchResume([]string{task.ID}) != 0 || mgr.RetryTask(task.ID) == nil {
		t.Fatal("restarted a completed task")
	}
	if _, err := mgr.SwitchTaskSource(task.ID, "other", "https://example.com/new.mkv"); err == nil {
		t.Fatal("switched a completed task")
	}
	if err := mgr.DeleteTask(task.ID, true); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(sibling); err != nil || string(data) != "independent recording" {
		t.Fatalf("sibling changed: %v", err)
	}
}

func TestDeleteRollbackRestoresMediaAndPartialFile(t *testing.T) {
	mgr, db := newAuditManager(t)
	defer mgr.Shutdown()
	saveAuditTask(t, db, "blocked", model.StatusCompleted)
	task, err := db.GetTaskByID("blocked")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{task.FilePath: "video", task.FilePath + ".part": "partial"}
	for path, payload := range files {
		if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixture, err := sql.Open("sqlite", db.GetDBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	if _, err := fixture.Exec(`CREATE TRIGGER abort_delete BEFORE DELETE ON download_tasks
		BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteTask(task.ID, true); err == nil {
		t.Fatal("expected database deletion to fail")
	}
	if _, err := db.GetTaskByID(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.Exec("DROP TRIGGER abort_delete"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteTask(task.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetTaskByID(task.ID); err != sql.ErrNoRows {
		t.Fatalf("record was not removed: %v", err)
	}
	for path, payload := range files {
		if data, err := os.ReadFile(path); err != nil || string(data) != payload {
			t.Fatalf("file %q was not restored: %v", path, err)
		}
	}
}

func TestInterruptedDeletionRecoversAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	db, err := storage.InitDB(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files := make(map[string]storage.StagedDeletion)
	for _, id := range []string{"before-rename", "rollback", "committed", "conflict"} {
		saveAuditTask(t, db, id, model.StatusCompleted)
		task, err := db.GetTaskByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(task.FilePath, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		planned, err := planTaskDeletion(task, "", true)
		if err != nil || len(planned) != 1 {
			t.Fatalf("planned %v: %v", planned, err)
		}
		if err := db.RecordDeletions(planned); err != nil {
			t.Fatal(err)
		}
		files[id] = planned[0]
		if id != "before-rename" {
			if err := os.Rename(task.FilePath, stagedPath(planned[0])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.DeleteTask("committed"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files["conflict"].Original, []byte("new file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.InitDB(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	manager := NewManager(reopened)
	defer manager.Shutdown()
	for _, id := range []string{"before-rename", "rollback", "conflict"} {
		want := id
		if id == "conflict" {
			want = "new file"
		}
		if data, err := os.ReadFile(files[id].Original); err != nil || string(data) != want {
			t.Fatalf("%s: %q %v", id, data, err)
		}
	}
	if data, err := os.ReadFile(stagedPath(files["conflict"])); err != nil || string(data) != "conflict" {
		t.Fatalf("lost conflicting file: %q %v", data, err)
	}
	for _, filename := range []string{files["committed"].Original, stagedPath(files["committed"]), stagedPath(files["rollback"])} {
		if _, err := os.Stat(filename); !os.IsNotExist(err) {
			t.Fatalf("unexpected file %s: %v", filename, err)
		}
	}
	if left, err := reopened.PendingDeletions(); err != nil || len(left) != 1 || left[0].TaskID != "conflict" {
		t.Fatalf("unresolved operations: %+v %v", left, err)
	}
	if count, err := manager.DeleteTasks([]string{"rollback"}, true); err != nil || count != 1 {
		t.Fatalf("unrelated conflict affected a new deletion: %d %v", count, err)
	}
}

func TestDeleteTasksRetainsFailedCleanup(t *testing.T) {
	mgr, db := newAuditManager(t)
	defer mgr.Shutdown()
	saveAuditTask(t, db, "blocked", model.StatusFailed)
	saveAuditTask(t, db, "ready", model.StatusPaused)
	task, err := db.GetTaskByID("blocked")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(task.FilePath, 0700); err != nil {
		t.Fatal(err)
	}
	if count, err := mgr.DeleteTasks([]string{"blocked", "ready", "ready"}, true); count != 1 || err == nil {
		t.Fatalf("deleted %d, err = %v", count, err)
	}
	remaining, err := db.GetAllTasks()
	if err != nil || len(remaining) != 1 || remaining[0].ID != "blocked" {
		t.Fatalf("remaining tasks = %+v, err = %v", remaining, err)
	}
	if _, err := os.Stat(task.FilePath); err != nil {
		t.Fatal(err)
	}
}

func TestSplitAutoMergeWaitsForLastRequest(t *testing.T) {
	mgr, db := newAuditManager(t)
	defer mgr.Shutdown()
	mgr.mu.Lock()
	mgr.closing = true
	mgr.mu.Unlock()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = t.TempDir()
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	episodes := []model.Episode{
		{Name: "1", URL: "https://example.org/1.mp4"},
		{Name: "2", URL: "https://example.org/2.mp4"},
		{Name: "3", URL: "https://example.org/3.mp4"},
	}
	first, err := mgr.CreateTasksBatchWithBatchID("show", "source", "owner", "viewer", episodes[:2], true, "batch", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range first {
		task.Status = model.StatusCompleted
		if err := db.SaveTaskState(task); err != nil {
			t.Fatal(err)
		}
	}
	if _, claimed, err := db.ClaimAutoMergeBatch(first[0].AutoMergeBatchID, "owner", "show"); err != nil || claimed {
		t.Fatalf("early claim: %v, %v", claimed, err)
	}
	last, err := mgr.CreateTasksBatchWithBatchID("show", "source", "owner", "viewer", episodes[2:], true, "batch", false)
	if err != nil {
		t.Fatal(err)
	}
	last[0].Status = model.StatusCompleted
	if err := db.SaveTaskState(last[0]); err != nil {
		t.Fatal(err)
	}
	ids, claimed, err := db.ClaimAutoMergeBatch("batch", "owner", "show")
	if err != nil || !claimed || len(ids) != 3 || ids[2] != last[0].ID {
		t.Fatalf("final claim: %v, %v, %v", ids, claimed, err)
	}
}

func TestTaskControlsWaitForPreviousWriter(t *testing.T) {
	for _, action := range []string{"retry", "switch", "delete", "batch delete"} {
		t.Run(action, func(t *testing.T) {
			mgr, db := newAuditManager(t)
			t.Cleanup(mgr.Shutdown)
			// The test drives the worker directly, so pending tasks stay queued.
			mgr.mu.Lock()
			mgr.closing = true
			mgr.mu.Unlock()
			saveAuditTask(t, db, "controlled", model.StatusDownloading)
			task, err := db.GetTaskByID("controlled")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			at := &activeTask{task: task, cancel: cancel, done: make(chan struct{})}
			mgr.mu.Lock()
			mgr.activeTasks[task.ID] = at
			mgr.mu.Unlock()
			release := make(chan struct{})
			workerStopped := make(chan struct{})
			go func() {
				defer close(workerStopped)
				<-ctx.Done()
				<-release
				at.mu.Lock()
				at.task.Status = model.StatusPaused
				at.task.Progress = 65
				at.mu.Unlock()
				mgr.finishDownloadTask(at)
			}()
			result := make(chan error, 1)
			go func() {
				switch action {
				case "retry":
					result <- mgr.RetryTask(task.ID)
				case "switch":
					_, err := mgr.SwitchTaskSource(task.ID, "new source", "https://cdn.example/new.m3u8")
					result <- err
				case "delete":
					result <- mgr.DeleteTask(task.ID, false)
				case "batch delete":
					if n, err := mgr.DeleteTasks([]string{task.ID}, false); err != nil || n != 1 {
						result <- os.ErrInvalid
					} else {
						result <- nil
					}
				}
			}()
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("task control did not cancel the old writer")
			}
			mgr.mu.RLock()
			registered := mgr.activeTasks[task.ID] == at
			mgr.mu.RUnlock()
			close(release)
			if !registered {
				t.Error("old writer lost its slot before it finished writing")
			}
			select {
			case err := <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("task control did not finish after writer shutdown")
			}
			<-workerStopped
			persisted, err := db.GetTaskByID(task.ID)
			if action == "delete" || action == "batch delete" {
				if err == nil && persisted != nil {
					t.Fatal("old worker resurrected a deleted task")
				}
			} else {
				if err != nil || persisted == nil || persisted.Status != model.StatusPending {
					t.Fatalf("requeued task = %+v, err = %v", persisted, err)
				}
				if action == "retry" && persisted.Progress != 65 {
					t.Fatalf("retry discarded final worker progress: %v", persisted.Progress)
				}
			}
		})
	}
}
