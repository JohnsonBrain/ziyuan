package downloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

// The test binary doubles as an FFmpeg process, allowing process cancellation and
// the manager's audio/video pipeline to be tested without an installed codec tool.
func init() {
	if os.Getenv("ZIYUAN_TEST_FFMPEG_HELPER") != "1" {
		return
	}
	if marker := os.Getenv("ZIYUAN_TEST_FFMPEG_MARKER"); marker != "" {
		if err := os.WriteFile(marker, []byte("started"), 0600); err != nil {
			os.Exit(2)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err := os.WriteFile(os.Args[len(os.Args)-1], []byte("muxed video and audio"), 0600); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func testFFmpegPath(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZIYUAN_TEST_FFMPEG_HELPER", "1")
	t.Setenv("FFMPEG_PATH", executable)
	return executable
}

func TestMergeReuseRequiresSameOrderedEpisodes(t *testing.T) {
	testFFmpegPath(t)
	manager, db := newAuditManager(t)
	defer manager.Shutdown()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = t.TempDir()
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two", "three"} {
		path := filepath.Join(settings.DownloadDir, id+".mp4")
		if err := os.WriteFile(path, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveTask(&model.DownloadTask{
			ID: id, UserID: "owner", Title: "show", Episode: id, FilePath: path, Status: model.StatusCompleted,
		}); err != nil {
			t.Fatal(err)
		}
	}
	manager.mergeSem <- struct{}{}
	defer func() { <-manager.mergeSem }()
	merge := func(ids ...string) *model.DownloadTask {
		t.Helper()
		task, err := manager.MergeEpisodes("show", ids, "", "owner", "viewer")
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	first := merge("one", "two")
	if repeat := merge("one", "two"); repeat.ID != first.ID {
		t.Fatal("identical merge started twice")
	}
	reversed := merge("two", "one")
	second := merge("two", "three")
	if first.ID == reversed.ID || first.ID == second.ID || reversed.ID == second.ID {
		t.Fatal("different merge inputs reused the same job")
	}
	if first.FilePath == reversed.FilePath || first.FilePath == second.FilePath || reversed.FilePath == second.FilePath {
		t.Fatal("different merge jobs share an output path")
	}
}

func TestCancelMergeStopsProcessAndPreservesSegments(t *testing.T) {
	merger := &Merger{enableFFmpeg: true, ffmpegPath: testFFmpegPath(t)}
	dir := t.TempDir()
	segment := filepath.Join(dir, "00000.ts")
	if err := os.WriteFile(segment, bytes.Repeat([]byte{0x47}, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ffmpeg-started")
	t.Setenv("ZIYUAN_TEST_FFMPEG_MARKER", marker)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	output := filepath.Join(t.TempDir(), "episode.mp4")
	result := make(chan error, 1)
	go func() { _, err := merger.MergeSegments(ctx, dir, output, 1); result <- err }()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("merge exited before process startup: %v", err)
		case <-deadline.C:
			t.Fatal("FFmpeg helper did not start")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled merge returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not stop FFmpeg")
	}
	if _, err := os.Stat(segment); err != nil {
		t.Fatalf("cancel discarded resumable media: %v", err)
	}
	for _, path := range []string{output, output[:len(output)-4] + ".ts"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cancel unexpectedly finalized %s: %v", path, err)
		}
	}
}

func TestSeparateAudioTaskUsesVideoCountForMerge(t *testing.T) {
	testFFmpegPath(t)
	t.Setenv("ALLOW_PRIVATE_NETWORKS", "true")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",URI=\"audio.m3u8\",DEFAULT=YES\n#EXT-X-STREAM-INF:BANDWIDTH=100,AUDIO=\"a\"\nvideo.m3u8\n")
		case "/video.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXTINF:1,\nvideo.ts\n#EXT-X-ENDLIST\n")
		case "/audio.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXTINF:1,\naudio.ts\n#EXT-X-ENDLIST\n")
		default:
			_, _ = w.Write(bytes.Repeat([]byte{0x47}, 1024))
		}
	}))
	defer srv.Close()
	mgr, db := newAuditManager(t)
	t.Cleanup(mgr.Shutdown)
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = t.TempDir()
	settings.EnableFFmpeg = true
	settings.MinFreeDiskGB = 0
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	task := &model.DownloadTask{
		ID: "split-audio", UserID: "u1", Title: "test", Episode: "1", SourceName: "test",
		SourceURL: srv.URL + "/master.m3u8", Status: model.StatusDownloading,
		TempDir:  filepath.Join(settings.DownloadDir, ".temp", "split-audio"),
		FilePath: filepath.Join(settings.DownloadDir, "out.mp4"),
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	at := &activeTask{task: task, cancel: cancel, done: make(chan struct{})}
	mgr.mu.Lock()
	mgr.activeTasks[task.ID] = at
	mgr.mu.Unlock()
	mgr.runM3U8Task(ctx, at)
	persisted, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Status != model.StatusCompleted {
		t.Fatalf("split-stream task failed: %s", persisted.ErrorMsg)
	}
	if persisted.TotalSegments != 2 || persisted.DownloadedSegments != 2 {
		t.Fatalf("combined progress = %d/%d, want 2/2", persisted.DownloadedSegments, persisted.TotalSegments)
	}
	if content, err := os.ReadFile(task.FilePath); err != nil || string(content) != "muxed video and audio" {
		t.Fatalf("mux output = %q, err = %v", content, err)
	}
}

func TestDeleteLocalMergeWaitsForFFmpegToStop(t *testing.T) {
	ffmpeg := testFFmpegPath(t)
	marker := filepath.Join(t.TempDir(), "merge-process-started")
	t.Setenv("ZIYUAN_TEST_FFMPEG_MARKER", marker)
	mgr, db := newAuditManager(t)
	t.Cleanup(mgr.Shutdown)
	mgr.mu.Lock()
	mgr.closing = true
	mgr.mu.Unlock()
	tempDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tempDir, "concat.txt"), []byte("file 'segment.ts'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "whole-season.mp4")
	task := &model.DownloadTask{
		ID: "active-merge", UserID: "u1", Title: "test", Episode: "全集合并", SourceName: "本地合并",
		Status: model.StatusMerging, FilePath: output, TempDir: tempDir,
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	at := &activeTask{task: task, cancel: cancel, done: make(chan struct{})}
	mgr.mu.Lock()
	mgr.activeTasks[task.ID] = at
	mgr.mu.Unlock()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		mgr.runMergeJob(ctx, at, ffmpeg, tempDir, output, 0)
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case <-workerDone:
			t.Fatal("merge ended before FFmpeg started")
		case <-deadline.C:
			t.Fatal("FFmpeg helper did not start")
		case <-ticker.C:
		}
	}
	if err := mgr.DeleteTask(task.ID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-workerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("delete returned without stopping the FFmpeg worker")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("deleted merge output remained or was recreated: %v", err)
	}
	if _, err := db.GetTaskByID(task.ID); err == nil {
		t.Fatal("deleted merge task was restored by the finishing worker")
	}
}
