package downloader

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// A resumed download whose .part file already holds the complete payload finishes
// with HTTP 416. That finalize step must surface a rename failure instead of
// returning success, which would mark the task completed while no playable file
// ever materialised at dstPath.
func TestDownloadDirectFileReportsFinalizeRenameFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes */10")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dst := filepath.Join(dir, "episode.mp4")
	if err := os.WriteFile(dst+".part", []byte("0123456789"), 0644); err != nil {
		t.Fatalf("write .part: %v", err)
	}
	// Occupy the destination path with a non-empty directory so the finalize rename
	// cannot succeed (both os.Remove and os.Rename fail on Windows and unix).
	if err := os.MkdirAll(filepath.Join(dst, "blocker"), 0755); err != nil {
		t.Fatalf("create blocker dir: %v", err)
	}

	pool := &WorkerPool{client: srv.Client()}
	err := pool.DownloadDirectFile(context.Background(), srv.URL+"/episode.mp4", dst, nil)
	if err == nil {
		t.Fatal("expected an error when the completed .part cannot be moved into place")
	}
}
