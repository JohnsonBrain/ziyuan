package downloader

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRangedPlaylistResumesOnlyMatchingSegments(t *testing.T) {
	const body = "headpartmorelast"
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/data" {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "data", time.Time{}, strings.NewReader(body))
			return
		}
		offset := 4
		if r.URL.Path == "/updated" {
			offset = 8
		}
		fmt.Fprintf(w, "#EXTM3U\n#EXT-X-MAP:URI=\"data\",BYTERANGE=\"4@0\"\n#EXTINF:1,\n#EXT-X-BYTERANGE:4@%d\ndata\n#EXTINF:1,\n#EXT-X-BYTERANGE:4\ndata\n#EXT-X-ENDLIST\n", offset)
	}))
	defer srv.Close()
	dir := t.TempDir()
	ctx := context.Background()
	pool := &WorkerPool{client: srv.Client(), concurrency: 3}
	for i, path := range []string{"/first", "/first", "/updated"} {
		pl, err := ParseM3U8(ctx, srv.Client(), srv.URL+path)
		if err != nil {
			t.Fatal(err)
		}
		if err := pool.DownloadSegments(ctx, pl, dir, nil); err != nil {
			t.Fatal(err)
		}
		if i == 1 && hits.Load() != 3 {
			t.Fatalf("identical playlist fetched %d ranges", hits.Load())
		}
		if i == 2 {
			out, err := NewMerger(false, "").mergePlaylist(ctx, pl, dir, filepath.Join(t.TempDir(), "out.mp4"))
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(out)
			if err != nil || string(data) != "headmorelast" || filepath.Ext(out) != ".mp4" {
				t.Fatalf("output %s: %q, %v", out, data, err)
			}
		}
	}
}

func TestRealFFmpegSingleFileHLS(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	dir := t.TempDir()
	cmd := exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "color=size=64x64:rate=8", "-f", "lavfi", "-i", "sine=frequency=440", "-t", "2", "-c:v", "mpeg4", "-g", "8", "-c:a", "aac", "-f", "hls", "-hls_time", "1", "-hls_segment_type", "fmp4", "-hls_flags", "single_file", "index.m3u8")
	cmd.Dir = dir
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate HLS: %v %s", err, data)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	ctx := context.Background()
	pl, err := ParseM3U8(ctx, srv.Client(), srv.URL+"/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	pool := &WorkerPool{client: srv.Client(), concurrency: 2}
	if err := pool.DownloadSegments(ctx, pl, work, nil); err != nil {
		t.Fatal(err)
	}
	out, err := (&Merger{enableFFmpeg: true, ffmpegPath: ffmpeg}).mergePlaylist(ctx, pl, work, filepath.Join(t.TempDir(), "video.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	tracks, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", out).Output()
	if err != nil || !bytes.Contains(tracks, []byte("audio")) || !bytes.Contains(tracks, []byte("video")) {
		t.Fatalf("tracks %q, err %v", tracks, err)
	}
}

func TestPlaylistRedirectUsesFinalURL(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/original.m3u8", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cdn/show/index.m3u8?auth=cdn", http.StatusFound)
	})
	mux.HandleFunc("/cdn/show/index.m3u8", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXTINF:2,\nsegment.ts\n#EXT-X-ENDLIST\n")
	})
	mux.HandleFunc("/cdn/show/key.bin", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("auth") != "cdn" {
			t.Error("key did not inherit the final playlist token")
		}
		fmt.Fprint(w, "0123456789abcdef")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	playlist, err := ParseM3U8(context.Background(), srv.Client(), srv.URL+"/original.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := playlist.Segments[0].URL, srv.URL+"/cdn/show/segment.ts?auth=cdn"; got != want {
		t.Fatalf("segment URL = %q, want %q", got, want)
	}
}

func TestPlaylistRequiresHeader(t *testing.T) {
	for _, body := range []string{"<html>upstream error</html>", "https://cdn.example/clip.ts\n"} {
		t.Run(body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
			defer srv.Close()
			if _, err := ParseM3U8(context.Background(), srv.Client(), srv.URL); err == nil {
				t.Fatal("accepted a non-playlist response as a playable segment")
			}
		})
	}
}

func TestPlaylistPreservesInitializationSectionOrder(t *testing.T) {
	content := "\xef\xbb\xbf#EXTM3U\n#EXT-X-MAP:URI=\"init-a.mp4\"\n#EXTINF:2,\na.m4s\n#EXT-X-DISCONTINUITY\n#EXT-X-MAP:URI=\"init-b.mp4\"\n#EXTINF:3,\nb.m4s\n#EXT-X-ENDLIST\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, content) }))
	defer srv.Close()
	playlist, err := ParseM3U8(context.Background(), srv.Client(), srv.URL+"/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i, segment := range playlist.Segments {
		got = append(got, strings.TrimPrefix(segment.URL, srv.URL+"/"))
		if segment.Index != i {
			t.Fatalf("segment index %d at position %d", segment.Index, i)
		}
	}
	if want := []string{"init-a.mp4", "a.m4s", "init-b.mp4", "b.m4s"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("segments = %v, want %v", got, want)
	}
}

func TestSeparateAudioFailureIsNotSilentlyIgnored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",URI=\"audio.m3u8\",DEFAULT=YES\n#EXT-X-STREAM-INF:BANDWIDTH=100,AUDIO=\"a\"\nvideo.m3u8\n")
		case "/video.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXTINF:1,\nvideo.ts\n#EXT-X-ENDLIST\n")
		default:
			http.Error(w, "audio unavailable", http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	if _, err := ParseM3U8(context.Background(), srv.Client(), srv.URL+"/master.m3u8"); err == nil {
		t.Fatal("audio playlist failed but the download would proceed with silent video")
	}
}

func TestSeparateAudioRequiresSuccessfulMux(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "audio"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "00000.ts"), filepath.Join(dir, "audio", "00000.ts")} {
		if err := os.WriteFile(path, []byte("media data"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := NewMerger(false, "").MergeSegments(context.Background(), dir, filepath.Join(t.TempDir(), "out.mp4"), 1); err == nil {
		t.Fatal("missing FFmpeg silently discarded separate audio")
	}
	if _, err := os.Stat(filepath.Join(dir, "audio", "00000.ts")); err != nil {
		t.Fatalf("failed merge destroyed retryable audio segments: %v", err)
	}
}
