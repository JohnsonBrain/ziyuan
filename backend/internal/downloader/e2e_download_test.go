package downloader

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestE2E_ParseDownloadMerge exercises the full local pipeline: parse an M3U8
// playlist, download every segment concurrently, then concatenate them with the
// non-FFmpeg merger. It runs against an in-process httptest server, so it needs
// no network and no ffmpeg binary.
func TestE2E_ParseDownloadMerge(t *testing.T) {
	// The download worker dials through the SSRF-safe transport, which blocks
	// loopback by default; allow it so it can reach the local test server.
	t.Setenv("ALLOW_PRIVATE_NETWORKS", "true")

	seg0 := bytes.Repeat([]byte{0x47}, 1024) // MPEG-TS sync byte, not HTML
	seg1 := bytes.Repeat([]byte{0x48}, 1024)

	mux := http.NewServeMux()
	mux.HandleFunc("/index.m3u8", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:1.0,\nseg0.ts\n#EXTINF:1.0,\nseg1.ts\n#EXT-X-ENDLIST\n")
	})
	mux.HandleFunc("/seg0.ts", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(seg0) })
	mux.HandleFunc("/seg1.ts", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(seg1) })

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()

	playlist, err := ParseM3U8(ctx, srv.Client(), srv.URL+"/index.m3u8")
	if err != nil {
		t.Fatalf("ParseM3U8 failed: %v", err)
	}
	if len(playlist.Segments) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(playlist.Segments))
	}

	tempDir := t.TempDir()
	pool := NewWorkerPool(2)
	if err := pool.DownloadSegments(ctx, playlist, tempDir, func(int, int, int64, bool) {}); err != nil {
		t.Fatalf("DownloadSegments failed: %v", err)
	}

	for _, name := range []string{"00000.ts", "00001.ts"} {
		fi, statErr := os.Stat(filepath.Join(tempDir, name))
		if statErr != nil || fi.Size() < 512 {
			t.Fatalf("segment %s missing or too small: %v", name, statErr)
		}
	}

	outPath := filepath.Join(t.TempDir(), "episode.ts")
	merger := NewMerger(false, "")
	mergedPath, err := merger.MergeSegments(ctx, tempDir, outPath, 2)
	if err != nil {
		t.Fatalf("MergeSegments failed: %v", err)
	}

	got, err := os.ReadFile(mergedPath)
	if err != nil {
		t.Fatalf("reading merged output failed: %v", err)
	}
	want := append(append([]byte{}, seg0...), seg1...)
	if !bytes.Equal(got, want) {
		t.Fatalf("merged content mismatch: got %d bytes, want %d", len(got), len(want))
	}
}
