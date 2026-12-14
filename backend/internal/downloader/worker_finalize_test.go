package downloader

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

func TestDownloadDirectFileRejectsHTMLChallengePage(t *testing.T) {
	page := "<!doctype html><html><body>access denied</body></html>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "episode.mp4")
	pool := &WorkerPool{client: srv.Client()}
	err := pool.DownloadDirectFile(context.Background(), srv.URL+"/episode.mp4", dst, nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "html") {
		t.Fatalf("expected HTML challenge response to fail, got %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("challenge page was finalized as a video file: %v", err)
	}
}

func TestResumedHTMLDoesNotOverwriteGoodPrefix(t *testing.T) {
	page := "<html>" + strings.Repeat("error", 1200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 1024-%d/%d", 1023+len(page), 1024+len(page)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "episode.mp4")
	prefix := strings.Repeat("a", 1024)
	if err := os.WriteFile(dst+".part", []byte(prefix), 0600); err != nil {
		t.Fatal(err)
	}
	if err := (&WorkerPool{client: srv.Client()}).DownloadDirectFile(context.Background(), srv.URL, dst, nil); err == nil {
		t.Fatal("accepted HTML in resumed response")
	}
	if data, err := os.ReadFile(dst + ".part"); err != nil || string(data) != prefix {
		t.Fatalf("partial changed: %v", err)
	}
}
