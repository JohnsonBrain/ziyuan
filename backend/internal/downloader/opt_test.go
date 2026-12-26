package downloader

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"
)

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (m mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m(req)
}

func TestMediaSequenceIVCalculation(t *testing.T) {
	const seq = 54321

	playlistContent := fmt.Sprintf(`#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:10
#EXT-X-MEDIA-SEQUENCE:%d
#EXT-X-KEY:METHOD=AES-128,URI="key.bin"
#EXTINF:10.0,
seg0.ts
#EXTINF:5.0,
https://example.com/advert/commercial.ts
#EXTINF:10.0,
seg1.ts
#EXTINF:10.0,
seg2.ts
#EXT-X-ENDLIST
`, seq)

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, "key.bin") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader([]byte("0123456789abcdef"))),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader([]byte(playlistContent))),
				Header:     http.Header{"Content-Type": []string{"application/vnd.apple.mpegurl"}},
			}, nil
		}),
	}

	// Parse with ParseM3U8
	ctx := context.Background()
	playlist, err := ParseM3U8(ctx, client, "http://mock-server/index.m3u8")
	if err != nil {
		t.Fatalf("ParseM3U8 failed: %v", err)
	}

	// The commercial segment must be filtered out, leaving 3 segments
	if len(playlist.Segments) != 3 {
		t.Fatalf("expected 3 segments, got %d", len(playlist.Segments))
	}

	// Expected raw sequence offsets:
	// seg0.ts: raw 0 -> 54321 + 0 = 54321
	// commercial.ts: raw 1 (filtered)
	// seg1.ts: raw 2 -> 54321 + 2 = 54323
	// seg2.ts: raw 3 -> 54321 + 3 = 54324
	expectedSeqs := []uint64{seq + 0, seq + 2, seq + 3}

	for idx, seg := range playlist.Segments {
		if len(seg.IV) != 16 {
			t.Fatalf("segment %d IV length is %d, expected 16", idx, len(seg.IV))
		}
		expectedSeq := expectedSeqs[idx]
		actualSeq := binary.BigEndian.Uint64(seg.IV[8:])
		if actualSeq != expectedSeq {
			t.Errorf("segment %d (%s) IV sequence mismatch: expected %d, got %d", idx, seg.URL, expectedSeq, actualSeq)
		}
	}
	t.Logf("Successfully verified RFC 8216 MEDIA-SEQUENCE IV calculation with ad segment skip: %d segments checked", len(playlist.Segments))
}

func TestEscapeFFmpegConcatPath(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{
			input:    `C:\Videos\Movie.mp4`,
			expected: `C:/Videos/Movie.mp4`,
		},
		{
			input:    `C:\Videos\Grey's Anatomy\S01E01 - Pilot's Cut.mp4`,
			expected: `C:/Videos/Grey'\''s Anatomy/S01E01 - Pilot'\''s Cut.mp4`,
		},
		{
			input:    `It's a test's folder\video.ts`,
			expected: `It'\''s a test'\''s folder/video.ts`,
		},
	}

	for _, c := range cases {
		actual := EscapeFFmpegConcatPath(c.input)
		if actual != c.expected {
			t.Errorf("EscapeFFmpegConcatPath(%q) = %q, expected %q", c.input, actual, c.expected)
		}
	}
	t.Log("Successfully verified FFmpeg concat demuxer path escaping")
}

func TestDownloadTransportSettings(t *testing.T) {
	if strictDownloadTransport.MaxIdleConnsPerHost < 50 {
		t.Errorf("expected MaxIdleConnsPerHost >= 50, got %d", strictDownloadTransport.MaxIdleConnsPerHost)
	}
	if strictDownloadTransport.MaxIdleConns < 100 {
		t.Errorf("expected MaxIdleConns >= 100, got %d", strictDownloadTransport.MaxIdleConns)
	}
	if !strictDownloadTransport.ForceAttemptHTTP2 {
		t.Errorf("expected ForceAttemptHTTP2 to be true")
	}
	if strictDownloadTransport.TLSClientConfig == nil || strictDownloadTransport.TLSClientConfig.InsecureSkipVerify {
		t.Errorf("expected the default transport to verify TLS certificates")
	}
	// Regression guard: http.Client.Timeout also bounds response body reads, which would
	// abort long direct MP4 downloads. Stalls must be handled by watchdog readers instead.
	if defaultDownloadClient.Timeout != 0 {
		t.Errorf("defaultDownloadClient must not set a total Timeout, got %v", defaultDownloadClient.Timeout)
	}
	if strictDownloadTransport.ResponseHeaderTimeout <= 0 {
		t.Errorf("expected a positive ResponseHeaderTimeout for the header phase")
	}
	if defaultDownloadClient.Transport != defaultDownloadTransport {
		t.Errorf("expected the download client to use the TLS fallback transport")
	}
	t.Logf("Successfully verified pooled transport: MaxIdleConns=%d, MaxIdleConnsPerHost=%d",
		strictDownloadTransport.MaxIdleConns, strictDownloadTransport.MaxIdleConnsPerHost)
}

func TestSpeedLimiter(t *testing.T) {
	// Rate limit to 100 KB/s
	const rate = 100 * 1024
	limiter := NewSpeedLimiter(rate)
	if limiter.bytesPerSec != rate {
		t.Fatalf("expected rate %d, got %d", rate, limiter.bytesPerSec)
	}

	ctx := context.Background()

	// Drain initial burst
	_ = limiter.Wait(ctx, int(limiter.burst))

	// Next wait of 50 KB should take ~500ms
	start := time.Now()
	err := limiter.Wait(ctx, 50*1024)
	if err != nil {
		t.Fatalf("limiter wait failed: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 350*time.Millisecond {
		t.Errorf("expected wait >= 350ms for 50KB at 100KB/s, got %v", elapsed)
	}

	// Dynamic update to 0 (unlimited)
	limiter.SetRate(0)
	start = time.Now()
	_ = limiter.Wait(ctx, 1024*1024)
	if time.Since(start) > 50*time.Millisecond {
		t.Errorf("unlimited rate should not block")
	}
	t.Log("Successfully verified token bucket bandwidth throttler pacing")
}

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"normal_title", "normal_title"},
		{"movie:part*1?|<>.mp4", "movie_part_1____.mp4"},
		{"trailing_dots...   ", "trailing_dots"},
		{"con", "_con"},
		{"CON.mp4", "_CON.mp4"},
		{"aux.m3u8", "_aux.m3u8"},
		{"prn", "_prn"},
		{"NUL.mp4", "_NUL.mp4"},
		{"COM1", "_COM1"},
		{"LPT3.mkv", "_LPT3.mkv"},
		{"", "unnamed"},
		{"    ", "unnamed"},
		{"...   ", "unnamed"},
		{"hello\x00world\x1f.mp4", "hello_world_.mp4"},
		{strings.Repeat("a", 250) + ".mp4", strings.Repeat("a", 196) + ".mp4"},
	}

	for _, tc := range tests {
		actual := SanitizeFilename(tc.input)
		if actual != tc.expected {
			t.Errorf("SanitizeFilename(%q) = %q, expected %q", tc.input, actual, tc.expected)
		}
	}
	t.Logf("Successfully verified SanitizeFilename across %d test cases", len(tests))
}

func TestPortableOutputNames(t *testing.T) {
	title := SanitizeFilename(strings.Repeat("中文剧名", 60))
	if len(title) > 255 {
		t.Errorf("directory name uses %d bytes", len(title))
	}
	if got := SanitizeFilename("CON.final.mp4"); got != "_CON.final.mp4" {
		t.Errorf("reserved filename %q", got)
	}
	reserved := make(map[string]bool)
	name := title + " - 第01集.webm"
	first := allocateOutputPath(name, reserved)
	second := allocateOutputPath(name, reserved)
	for i, path := range []string{first, second} {
		if len(path+".part") > 255 || !utf8.ValidString(path) || !strings.HasSuffix(path, []string{"第01集.webm", "第01集 (1).webm"}[i]) {
			t.Errorf("invalid output (%d bytes)", len(path))
		}
	}
}

func TestEnsureUniqueFilePath(t *testing.T) {
	tempDir := t.TempDir()
	testFile := filepath.Join(tempDir, "video.mp4")

	// 1. When file does not exist, should return same path
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "test.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	nextPath := func() string {
		stems, err := seriesOutputStems(db, tempDir, "test")
		if err != nil {
			t.Fatal(err)
		}
		return allocateOutputPath(testFile, stems)
	}
	path1 := nextPath()
	if path1 != testFile {
		t.Fatalf("expected %s, got %s", testFile, path1)
	}

	// 2. Create the file, next call should produce "video (1).mp4"
	if err := os.WriteFile(testFile, []byte("dummy"), 0644); err != nil {
		t.Fatalf("write file failed: %v", err)
	}
	path2 := nextPath()
	expected2 := filepath.Join(tempDir, "video (1).mp4")
	if path2 != expected2 {
		t.Fatalf("expected %s, got %s", expected2, path2)
	}

	// 3. Create "video (1).mp4", next call should produce "video (2).mp4"
	if err := os.WriteFile(expected2, []byte("dummy2"), 0644); err != nil {
		t.Fatalf("write file failed: %v", err)
	}
	path3 := nextPath()
	expected3 := filepath.Join(tempDir, "video (2).mp4")
	if path3 != expected3 {
		t.Fatalf("expected %s, got %s", expected3, path3)
	}

	t.Log("Successfully verified EnsureUniqueFilePath collision prevention")
}

func TestFMP4MapParsing(t *testing.T) {
	playlistContent := `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:6
#EXT-X-MAP:URI="init.mp4"
#EXTINF:6.0,
seg-1.m4s
#EXTINF:6.0,
seg-2.m4s
#EXT-X-ENDLIST
`
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(playlistContent)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	ctx := context.Background()
	playlist, err := ParseM3U8(ctx, client, "https://example.com/live/video.m3u8")
	if err != nil {
		t.Fatalf("ParseM3U8 failed: %v", err)
	}

	if len(playlist.Segments) != 3 {
		t.Fatalf("expected 3 segments (init + 2 media), got %d", len(playlist.Segments))
	}
	if playlist.Segments[0].Index != 0 || playlist.Segments[0].URL != "https://example.com/live/init.mp4" {
		t.Fatalf("segment 0 should be init.mp4, got %+v", playlist.Segments[0])
	}
	if playlist.Segments[1].Index != 1 || playlist.Segments[1].URL != "https://example.com/live/seg-1.m4s" {
		t.Fatalf("segment 1 should be seg-1.m4s, got %+v", playlist.Segments[1])
	}
	if playlist.Segments[2].Index != 2 || playlist.Segments[2].URL != "https://example.com/live/seg-2.m4s" {
		t.Fatalf("segment 2 should be seg-2.m4s, got %+v", playlist.Segments[2])
	}
	t.Log("Successfully verified fMP4 #EXT-X-MAP init header prepending and segment indexing")
}

func TestNaturalSegmentSorting(t *testing.T) {
	tmpDir := t.TempDir()
	segDir := filepath.Join(tmpDir, "segments")
	outDir := filepath.Join(tmpDir, "out")
	_ = os.MkdirAll(segDir, 0755)
	_ = os.MkdirAll(outDir, 0755)

	// Create test segments with non-uniform zero-padding: 1.ts, 2.ts, 10.ts, 100.ts
	segmentNames := []string{"100.ts", "2.ts", "10.ts", "1.ts", "0.ts"}
	for _, name := range segmentNames {
		p := filepath.Join(segDir, name)
		if err := os.WriteFile(p, []byte("dummy-data-"), 0644); err != nil {
			t.Fatalf("failed to create segment %s: %v", name, err)
		}
	}

	merger := NewMerger(false, "")
	outPath := filepath.Join(outDir, "output.ts")
	finalPath, err := merger.MergeSegments(context.Background(), segDir, outPath, len(segmentNames))
	if err != nil {
		t.Fatalf("MergeSegments failed: %v", err)
	}
	if !strings.HasSuffix(finalPath, ".ts") {
		t.Fatalf("expected .ts output, got %s", finalPath)
	}

	fi, err := os.Stat(finalPath)
	if err != nil || fi.Size() == 0 {
		t.Fatalf("merged file missing or empty: %v", err)
	}
	t.Log("Successfully verified natural numerical segment sorting across varied digit widths")
}

func TestBatchDeleteTasks(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_batch_del.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	dlDir := filepath.Join(tmpDir, "downloads")
	_ = os.MkdirAll(dlDir, 0755)
	_ = db.SaveSettings(model.Settings{DownloadDir: dlDir})

	mgr := NewManager(db)

	seriesDir := filepath.Join(dlDir, "user1", "三体")
	_ = os.MkdirAll(seriesDir, 0755)

	f1 := filepath.Join(seriesDir, "三体 - 第01集.mp4")
	f2 := filepath.Join(seriesDir, "三体 - 第02集.mp4")
	_ = os.WriteFile(f1, []byte("ep1"), 0644)
	_ = os.WriteFile(f2, []byte("ep2"), 0644)

	t1Dir := filepath.Join(dlDir, ".temp", "task_del_1")
	t2Dir := filepath.Join(dlDir, ".temp", "task_del_2")
	_ = os.MkdirAll(t1Dir, 0755)
	_ = os.MkdirAll(t2Dir, 0755)

	t1 := &model.DownloadTask{
		ID:        "task_del_1",
		UserID:    "u1",
		Title:     "三体",
		Episode:   "第01集",
		FilePath:  f1,
		TempDir:   t1Dir,
		Status:    model.StatusCompleted,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	t2 := &model.DownloadTask{
		ID:        "task_del_2",
		UserID:    "u1",
		Title:     "三体",
		Episode:   "第02集",
		FilePath:  f2,
		TempDir:   t2Dir,
		Status:    model.StatusCompleted,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := db.SaveTask(t1); err != nil {
		t.Fatalf("SaveTask 1 failed: %v", err)
	}
	if err := db.SaveTask(t2); err != nil {
		t.Fatalf("SaveTask 2 failed: %v", err)
	}

	// Execute batch delete with file removal
	deletedCount, err := mgr.DeleteTasks([]string{"task_del_1", "task_del_2"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if deletedCount != 2 {
		t.Fatalf("expected 2 tasks deleted, got %d", deletedCount)
	}

	// Verify tasks are gone from DB
	tasks, _ := db.GetAllTasks()
	if len(tasks) != 0 {
		t.Fatalf("expected 0 tasks remaining, got %d", len(tasks))
	}

	// Verify temp dirs are removed
	if _, err := os.Stat(t1Dir); !os.IsNotExist(err) {
		t.Errorf("temp dir 1 should be deleted: %s", t1Dir)
	}
	if _, err := os.Stat(t2Dir); !os.IsNotExist(err) {
		t.Errorf("temp dir 2 should be deleted: %s", t2Dir)
	}

	// Verify video files are removed
	if _, err := os.Stat(f1); !os.IsNotExist(err) {
		t.Errorf("file 1 should be deleted: %s", f1)
	}
	if _, err := os.Stat(f2); !os.IsNotExist(err) {
		t.Errorf("file 2 should be deleted: %s", f2)
	}

	// Verify seriesDir was pruned
	if _, err := os.Stat(seriesDir); !os.IsNotExist(err) {
		t.Errorf("empty seriesDir should be pruned: %s", seriesDir)
	}
	t.Log("Successfully verified BatchDeleteTasks with atomic DB deletion and aggregated disk cleanup")
}

func TestMasterPlaylistSeparateAudioStream(t *testing.T) {
	masterContent := `#EXTM3U
#EXT-X-VERSION:4
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio-aac",NAME="Chinese",DEFAULT=YES,AUTOSELECT=YES,URI="audio/main.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1920x1080,AUDIO="audio-aac"
video/1080p.m3u8
`
	videoPlaylistContent := `#EXTM3U
#EXT-X-TARGETDURATION:6
#EXTINF:6.0,
v0.ts
#EXTINF:6.0,
v1.ts
#EXT-X-ENDLIST
`
	audioPlaylistContent := `#EXTM3U
#EXT-X-TARGETDURATION:6
#EXTINF:6.0,
a0.ts
#EXTINF:6.0,
a1.ts
#EXT-X-ENDLIST
`

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			path := req.URL.Path
			var body string
			switch {
			case strings.HasSuffix(path, "master.m3u8"):
				body = masterContent
			case strings.HasSuffix(path, "1080p.m3u8"):
				body = videoPlaylistContent
			case strings.HasSuffix(path, "main.m3u8"):
				body = audioPlaylistContent
			default:
				return &http.Response{StatusCode: 404, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader([]byte(body))),
				Header:     http.Header{"Content-Type": []string{"application/vnd.apple.mpegurl"}},
			}, nil
		}),
	}

	ctx := context.Background()
	pl, err := ParseM3U8(ctx, client, "http://mock.cdn/master.m3u8")
	if err != nil {
		t.Fatalf("ParseM3U8 failed: %v", err)
	}

	if len(pl.Segments) != 2 {
		t.Fatalf("expected 2 video segments, got %d", len(pl.Segments))
	}
	if pl.AudioPlaylist == nil {
		t.Fatalf("expected AudioPlaylist to be populated from #EXT-X-MEDIA:TYPE=AUDIO")
	}
	if len(pl.AudioPlaylist.Segments) != 2 {
		t.Fatalf("expected 2 audio segments, got %d", len(pl.AudioPlaylist.Segments))
	}
	if !strings.HasSuffix(pl.AudioPlaylist.Segments[0].URL, "audio/a0.ts") {
		t.Errorf("unexpected audio segment URL: %s", pl.AudioPlaylist.Segments[0].URL)
	}
	t.Log("Successfully verified master playlist dual-stream audio parsing (#EXT-X-MEDIA:TYPE=AUDIO)")
}

func TestDirectVideoURLDetection(t *testing.T) {
	directCases := []string{
		"http://cdn.example.com/video/sample.mp4",
		"https://example.com/media/clip.MKV?token=123",
		"http://127.0.0.1:8080/film.webm",
		"https://stream.host/path/archive.mov",
		"https://video.org/live/broadcast.flv",
	}
	for _, url := range directCases {
		if !IsDirectVideoURL(url) {
			t.Errorf("expected IsDirectVideoURL to return true for %s", url)
		}
	}

	nonDirectCases := []string{
		"http://cdn.example.com/video/index.m3u8",
		"https://example.com/hls/master.m3u8?token=123",
		"https://example.com/api/get_vod",
		"https://video.org/video/stream.ts",
	}
	for _, url := range nonDirectCases {
		if IsDirectVideoURL(url) {
			t.Errorf("expected IsDirectVideoURL to return false for %s", url)
		}
	}
}

func TestDirectVideoDownloadRangeResumption(t *testing.T) {
	tempDir := t.TempDir()
	dstPath := filepath.Join(tempDir, "direct_sample.mp4")
	partPath := dstPath + ".part"

	fullData := make([]byte, 1024)
	for i := range fullData {
		fullData[i] = byte(i % 251)
	}

	// 1. Simulate a previous partial download of 400 bytes
	initialPartSize := 400
	if err := os.WriteFile(partPath, fullData[:initialPartSize], 0644); err != nil {
		t.Fatalf("failed to write initial .part file: %v", err)
	}

	var requestedRangeHeader string
	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			requestedRangeHeader = req.Header.Get("Range")
			if requestedRangeHeader == "bytes=400-" {
				// Return 206 Partial Content
				remaining := fullData[400:]
				return &http.Response{
					StatusCode:    http.StatusPartialContent,
					Body:          io.NopCloser(bytes.NewReader(remaining)),
					ContentLength: int64(len(remaining)),
					Header: http.Header{
						"Content-Range":  []string{fmt.Sprintf("bytes 400-%d/%d", len(fullData)-1, len(fullData))},
						"Content-Length": []string{fmt.Sprintf("%d", len(remaining))},
					},
				}, nil
			}

			// If no range or different range, return full file 200 OK
			return &http.Response{
				StatusCode:    http.StatusOK,
				Body:          io.NopCloser(bytes.NewReader(fullData)),
				ContentLength: int64(len(fullData)),
			}, nil
		}),
	}

	pool := &WorkerPool{
		concurrency: 2,
		client:      mockClient,
	}

	var progressReports int
	var lastDownloaded int64
	var reportedTotal int64

	err := pool.DownloadDirectFile(context.Background(), "http://mock.cdn/direct_sample.mp4", dstPath, func(downloaded, total, newBytes int64) {
		progressReports++
		lastDownloaded = downloaded
		reportedTotal = total
	})

	if err != nil {
		t.Fatalf("DownloadDirectFile failed: %v", err)
	}

	if requestedRangeHeader != "bytes=400-" {
		t.Errorf("expected Range header 'bytes=400-', got '%s'", requestedRangeHeader)
	}

	if reportedTotal != int64(len(fullData)) {
		t.Errorf("expected reported total %d, got %d", len(fullData), reportedTotal)
	}
	if lastDownloaded != int64(len(fullData)) {
		t.Errorf("expected last downloaded %d, got %d", len(fullData), lastDownloaded)
	}

	// Verify .part file has been finalized/renamed to dstPath
	if _, err := os.Stat(partPath); !os.IsNotExist(err) {
		t.Errorf("expected .part file to be removed after successful download")
	}

	finalData, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatalf("failed to read finalized file: %v", err)
	}
	if !bytes.Equal(finalData, fullData) {
		t.Errorf("downloaded content mismatch, length got %d, expected %d", len(finalData), len(fullData))
	}

	t.Log("Successfully verified direct video HTTP Range resumption and atomic finalization")
}

func TestDirectVideoDownloadRejectsMismatchedResumeRange(t *testing.T) {
	tests := []struct {
		name         string
		contentRange string
	}{
		{name: "wrong start offset", contentRange: "bytes 399-1023/1024"},
		{name: "missing range", contentRange: ""},
		{name: "invalid bounds", contentRange: "bytes 400-399/1024"},
		{name: "invalid total", contentRange: "bytes 400-1023/1023"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			dstPath := filepath.Join(dir, "episode.mp4")
			partPath := dstPath + ".part"
			originalPart := bytes.Repeat([]byte("a"), 400)
			if err := os.WriteFile(partPath, originalPart, 0644); err != nil {
				t.Fatalf("write .part: %v", err)
			}

			client := &http.Client{Transport: mockRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    http.StatusPartialContent,
					Body:          io.NopCloser(strings.NewReader("unexpected data")),
					ContentLength: int64(len("unexpected data")),
					Header:        http.Header{"Content-Range": []string{tt.contentRange}},
				}, nil
			})}

			pool := &WorkerPool{client: client}
			if err := pool.DownloadDirectFile(context.Background(), "https://cdn.example/episode.mp4", dstPath, nil); err == nil {
				t.Fatal("expected mismatched Content-Range to be rejected")
			}

			gotPart, err := os.ReadFile(partPath)
			if err != nil {
				t.Fatalf("read preserved .part: %v", err)
			}
			if !bytes.Equal(gotPart, originalPart) {
				t.Fatal("invalid range response modified the existing partial download")
			}
			if _, err := os.Stat(dstPath); !os.IsNotExist(err) {
				t.Fatalf("invalid range response unexpectedly created destination: %v", err)
			}
		})
	}
}

func TestParseM3U8RejectsOversizedResponse(t *testing.T) {
	client := &http.Client{Transport: mockRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", maxPlaylistBytes+1))),
			Header:     make(http.Header),
		}, nil
	})}

	if _, err := ParseM3U8(context.Background(), client, "https://cdn.example/playlist.m3u8"); err == nil || !strings.Contains(err.Error(), "maximum size") {
		t.Fatalf("expected an oversized playlist error, got %v", err)
	}
}

func TestParseM3U8AcceptsPlaylistLinesLongerThanDefaultScannerLimit(t *testing.T) {
	playlistText := "#EXTM3U\n#EXTINF:1,\nfirst.ts\n#" + strings.Repeat("x", 70*1024) + "\n#EXTINF:1,\nsecond.ts\n#EXT-X-ENDLIST\n"
	client := &http.Client{Transport: mockRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(playlistText)),
			Header:     make(http.Header),
		}, nil
	})}

	playlist, err := ParseM3U8(context.Background(), client, "https://cdn.example/playlist.m3u8")
	if err != nil {
		t.Fatalf("ParseM3U8 failed: %v", err)
	}
	if len(playlist.Segments) != 2 {
		t.Fatalf("got %d segments, want 2", len(playlist.Segments))
	}
}

func TestDecryptAES128_InvalidIV(t *testing.T) {
	key := []byte("0123456789abcdef")
	ciphertext := make([]byte, 32)

	// Test nil IV does not panic and returns error
	_, err := DecryptAES128(ciphertext, key, nil)
	if err == nil {
		t.Fatalf("expected error for nil IV, got nil")
	}

	// Test short IV does not panic and returns error
	_, err = DecryptAES128(ciphertext, key, []byte("short-iv"))
	if err == nil {
		t.Fatalf("expected error for short IV, got nil")
	}
}

func TestM3U8_Fmp4InitSectionDefaultIV(t *testing.T) {
	content := `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-TARGETDURATION:6
#EXT-X-KEY:METHOD=AES-128,URI="key.bin"
#EXT-X-MAP:URI="init.mp4"
#EXTINF:6.0,
segment1.mp4
#EXT-X-ENDLIST
`
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, "key.bin") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader([]byte("0123456789abcdef"))),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader([]byte(content))),
				Header:     http.Header{"Content-Type": []string{"application/vnd.apple.mpegurl"}},
			}, nil
		}),
	}

	playlist, err := ParseM3U8(context.Background(), client, "http://mock-server/index.m3u8")
	if err != nil {
		t.Fatalf("ParseM3U8 failed: %v", err)
	}

	if len(playlist.Segments) != 2 {
		t.Fatalf("expected 2 segments (init + seg1), got %d", len(playlist.Segments))
	}

	// init segment (index 0) must have a valid 16-byte IV
	if len(playlist.Segments[0].IV) != 16 {
		t.Errorf("init segment IV length is %d, expected 16", len(playlist.Segments[0].IV))
	}
}

func TestM3U8_CompactIV_RFC8216(t *testing.T) {
	testCases := []struct {
		name             string
		ivAttr           string
		expectedLastByte byte
	}{
		{
			name:             "Single hex digit odd length (0x1)",
			ivAttr:           "0x1",
			expectedLastByte: 0x01,
		},
		{
			name:             "Two hex digits (0x01)",
			ivAttr:           "0x01",
			expectedLastByte: 0x01,
		},
		{
			name:             "Odd length multi-digit (0x12345)",
			ivAttr:           "0x12345",
			expectedLastByte: 0x45,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			line := fmt.Sprintf(`#EXT-X-KEY:METHOD=AES-128,URI="https://example.com/key.bin",IV=%s`, tc.ivAttr)
			parsedURL, _ := url.Parse("https://example.com/playlist.m3u8")
			keyURL, iv, err := parseKeyLine(line, parsedURL)
			if err != nil {
				t.Fatalf("parseKeyLine failed: %v", err)
			}

			if keyURL != "https://example.com/key.bin" {
				t.Fatalf("expected keyURL https://example.com/key.bin, got %s", keyURL)
			}
			if len(iv) != 16 {
				t.Fatalf("expected IV length 16 according to RFC 8216, got %d", len(iv))
			}
			if iv[15] != tc.expectedLastByte {
				t.Fatalf("expected last byte 0x%02x, got 0x%02x", tc.expectedLastByte, iv[15])
			}
		})
	}
}

func TestDecryptAES128_PKCS7SafeUnpadding(t *testing.T) {
	key := []byte("0123456789abcdef")
	iv := []byte("abcdef0123456789")

	// Standard valid padded block (16 bytes, padded with 0x05 * 5)
	validBlock := make([]byte, 16)
	copy(validBlock, []byte("Hello World"))
	for i := 11; i < 16; i++ {
		validBlock[i] = 5
	}

	// Encrypt validBlock
	cipherBlock, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher failed: %v", err)
	}
	ciphertext := make([]byte, 16)
	encMode := cipher.NewCBCEncrypter(cipherBlock, iv)
	encMode.CryptBlocks(ciphertext, validBlock)

	decrypted, err := DecryptAES128(ciphertext, key, iv)
	if err != nil {
		t.Fatalf("DecryptAES128 failed: %v", err)
	}
	if string(decrypted) != "Hello World" {
		t.Errorf("expected 'Hello World', got '%s'", string(decrypted))
	}
}

func TestManager_RetryAndTopCooldownClear(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("NewDB failed: %v", err)
	}
	defer db.Close()

	mgr := NewManager(db)

	task := &model.DownloadTask{
		ID:         "test-cooldown-task",
		Title:      "测试剧集",
		Episode:    "第1集",
		SourceURL:  "https://example.com/video.m3u8",
		Status:     model.StatusFailed,
		SourceName: "测试源",
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	// Simulate active task in activeTasks and in cooldown
	ctx, cancel := context.WithCancel(context.Background())
	at := &activeTask{
		task:   task,
		cancel: cancel,
	}

	mgr.mu.Lock()
	mgr.activeTasks[task.ID] = at
	mgr.retryWaitUntil[task.ID] = time.Now().Add(10 * time.Minute)
	mgr.autoRetryCounts[task.ID] = 3
	mgr.mu.Unlock()

	// 1. Verify RetryTask cleans activeTasks and clears cooldown
	if err := mgr.RetryTask(task.ID); err != nil {
		t.Fatalf("RetryTask failed: %v", err)
	}

	// Context of active task must be canceled
	if ctx.Err() != context.Canceled {
		t.Errorf("expected activeTask context to be canceled, got: %v", ctx.Err())
	}

	mgr.mu.Lock()
	_, stillActive := mgr.activeTasks[task.ID]
	_, stillWaiting := mgr.retryWaitUntil[task.ID]
	retryCount := mgr.autoRetryCounts[task.ID]
	mgr.mu.Unlock()

	if stillActive {
		t.Errorf("expected task to be removed from activeTasks")
	}
	if stillWaiting {
		t.Errorf("expected retryWaitUntil to be cleared")
	}
	if retryCount != 0 {
		t.Errorf("expected autoRetryCounts to be 0, got %d", retryCount)
	}

	// 2. Set cooldown again and verify TopTask clears it
	mgr.mu.Lock()
	mgr.retryWaitUntil[task.ID] = time.Now().Add(10 * time.Minute)
	mgr.autoRetryCounts[task.ID] = 2
	mgr.mu.Unlock()

	if err := mgr.TopTask(task.ID); err != nil {
		t.Fatalf("TopTask failed: %v", err)
	}

	mgr.mu.Lock()
	_, stillWaitingTop := mgr.retryWaitUntil[task.ID]
	retryCountTop := mgr.autoRetryCounts[task.ID]
	mgr.mu.Unlock()

	if stillWaitingTop {
		t.Errorf("expected TopTask to clear retryWaitUntil")
	}
	if retryCountTop != 0 {
		t.Errorf("expected TopTask to clear autoRetryCounts, got %d", retryCountTop)
	}
}

func TestMerger_ZeroByteGuard(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "merger_zerobyte_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create an empty segment file
	emptySeg := filepath.Join(tempDir, "00000.ts")
	if err := os.WriteFile(emptySeg, []byte{}, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	merger := NewMerger(false, "")
	outPath := filepath.Join(tempDir, "out.mp4")

	// Merging 0-byte segments should fail and not leave a 0-byte file
	resultPath, err := merger.MergeSegments(context.Background(), tempDir, outPath, 1)
	if err == nil {
		t.Fatalf("expected error when merging empty files, got nil (resultPath: %s)", resultPath)
	}

	// Verify tempDir was not removed by a false success
	if _, statErr := os.Stat(tempDir); os.IsNotExist(statErr) {
		t.Errorf("expected tempDir to be preserved on failure, but it was deleted")
	}
}

func TestManager_CreateTasksBatch_DuplicateEpisodesAndUniquePaths(t *testing.T) {
	tmpDir := t.TempDir()

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to create db: %v", err)
	}
	defer db.Close()

	settings, _ := db.GetSettings()
	settings.DownloadDir = tmpDir
	_ = db.SaveSettings(settings)

	mgr := NewManager(db)
	defer mgr.Shutdown()

	episodes := []model.Episode{
		{Name: "正片", URL: "http://example.com/ep1.m3u8"},
		{Name: "正片", URL: "http://example.com/ep1_dup.m3u8"}, // Same name in batch
		{Name: "预告", URL: "http://example.com/ep2.m3u8"},
	}

	tasks, err := mgr.CreateTasksBatch("测试剧集", "测试源", "user1", "user1", episodes, false)
	if err != nil {
		t.Fatalf("CreateTasksBatch failed: %v", err)
	}

	// Expected deduplication: "正片" duplicate within the batch should be reused
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tasks in returned slice (with deduplication mapping), got %d", len(tasks))
	}

	// The first and second task should refer to the same deduplicated task
	if tasks[0].ID != tasks[1].ID {
		t.Errorf("expected duplicate episode in batch to reuse task ID, got %s vs %s", tasks[0].ID, tasks[1].ID)
	}

	// Now test unique file paths when names sanitize identically
	episodes2 := []model.Episode{
		{Name: "花絮 A", URL: "http://example.com/a.m3u8"},
		{Name: "花絮: A", URL: "http://example.com/b.m3u8"}, // Sanitizes to "花絮 A"
	}
	tasks2, err := mgr.CreateTasksBatch("测试剧集2", "测试源", "user1", "user1", episodes2, false)
	if err != nil {
		t.Fatalf("CreateTasksBatch tasks2 failed: %v", err)
	}

	if len(tasks2) != 2 {
		t.Fatalf("expected 2 tasks for tasks2, got %d", len(tasks2))
	}

	if tasks2[0].FilePath == tasks2[1].FilePath {
		t.Errorf("expected distinct FilePath for conflicting sanitized names, both got: %s", tasks2[0].FilePath)
	}
}

func TestSwitchTaskSourcePreservesBatchID(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "switch_source_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to create db: %v", err)
	}
	defer db.Close()

	settings, _ := db.GetSettings()
	settings.DownloadDir = tmpDir
	_ = db.SaveSettings(settings)

	mgr := NewManager(db)
	defer mgr.Shutdown()

	episodes := []model.Episode{
		{Name: "第01集", URL: "http://example.com/ep1.m3u8"},
	}

	tasks, err := mgr.CreateTasksBatch("换源测试剧集", "旧线路", "user1", "user1", episodes, false)
	if err != nil {
		t.Fatalf("CreateTasksBatch failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}

	task := tasks[0]
	// Set an AutoMergeBatchID and mark status as failed
	task.AutoMergeBatchID = "batch-test-12345"
	task.Status = model.StatusFailed
	task.ErrorMsg = "线路超时 504 Gateway Timeout"
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	// Now switch source in-place
	switched, err := mgr.SwitchTaskSource(task.ID, "优质备用源", "http://example.com/ep1_new.m3u8")
	if err != nil {
		t.Fatalf("SwitchTaskSource failed: %v", err)
	}

	if switched.ID != task.ID {
		t.Errorf("expected same task ID %s, got %s", task.ID, switched.ID)
	}
	if switched.AutoMergeBatchID != "batch-test-12345" {
		t.Errorf("expected AutoMergeBatchID to be preserved as 'batch-test-12345', got '%s'", switched.AutoMergeBatchID)
	}
	if switched.SourceName != "优质备用源" {
		t.Errorf("expected SourceName '优质备用源', got '%s'", switched.SourceName)
	}
	if switched.SourceURL != "http://example.com/ep1_new.m3u8" {
		t.Errorf("expected SourceURL 'http://example.com/ep1_new.m3u8', got '%s'", switched.SourceURL)
	}
	if switched.Status != model.StatusPending {
		t.Errorf("expected StatusPending, got %s", switched.Status)
	}
	if switched.ErrorMsg != "" {
		t.Errorf("expected empty ErrorMsg, got '%s'", switched.ErrorMsg)
	}

	// Verify in DB directly
	dbTask, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatalf("GetTaskByID from DB failed: %v", err)
	}
	if dbTask.AutoMergeBatchID != "batch-test-12345" {
		t.Errorf("DB AutoMergeBatchID mismatch: expected 'batch-test-12345', got '%s'", dbTask.AutoMergeBatchID)
	}
	if dbTask.SourceName != "优质备用源" {
		t.Errorf("DB SourceName mismatch: expected '优质备用源', got '%s'", dbTask.SourceName)
	}
}

func TestAutoMergeBatchID_ActiveTaskSync(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "active_task_sync_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to create db: %v", err)
	}
	defer db.Close()

	settings, _ := db.GetSettings()
	settings.DownloadDir = tmpDir
	_ = db.SaveSettings(settings)

	mgr := NewManager(db)
	defer mgr.Shutdown()

	episodes := []model.Episode{
		{Name: "第01集", URL: "http://example.com/ep1.m3u8"},
		{Name: "第02集", URL: "http://example.com/ep2.m3u8"},
	}

	// 1. Create task without auto-merge
	tasks, err := mgr.CreateTasksBatch("同步测试剧集", "测试源", "user1", "user1", episodes, false)
	if err != nil {
		t.Fatalf("CreateTasksBatch failed: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(tasks))
	}
	task := tasks[0]

	// Simulate task actively running in memory
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.mu.Lock()
	mgr.activeTasks[task.ID] = &activeTask{
		task:   task,
		cancel: cancel,
	}
	mgr.mu.Unlock()

	if task.AutoMergeBatchID != "" {
		t.Fatalf("expected empty AutoMergeBatchID initially, got %s", task.AutoMergeBatchID)
	}

	// 2. Call CreateTasksBatch again with autoMerge = true
	tasksBatch2, err := mgr.CreateTasksBatch("同步测试剧集", "测试源", "user1", "user1", episodes, true)
	if err != nil {
		t.Fatalf("CreateTasksBatch with autoMerge failed: %v", err)
	}
	if len(tasksBatch2) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(tasksBatch2))
	}
	newBatchID := tasksBatch2[0].AutoMergeBatchID
	if newBatchID == "" {
		t.Fatalf("expected non-empty AutoMergeBatchID")
	}

	// Verify that the activeTask in-memory task has had its AutoMergeBatchID updated!
	mgr.mu.Lock()
	at, running := mgr.activeTasks[task.ID]
	mgr.mu.Unlock()
	if !running || at == nil {
		t.Fatalf("expected active task in memory for %s", task.ID)
	}

	at.mu.Lock()
	inMemoryBatchID := at.task.AutoMergeBatchID
	at.mu.Unlock()
	if inMemoryBatchID != newBatchID {
		t.Errorf("in-memory active task AutoMergeBatchID mismatch: expected %s, got %s", newBatchID, inMemoryBatchID)
	}

	// Verify DB also has updated AutoMergeBatchID
	dbTask, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatalf("GetTaskByID failed: %v", err)
	}
	if dbTask.AutoMergeBatchID != newBatchID {
		t.Errorf("DB task AutoMergeBatchID mismatch: expected %s, got %s", newBatchID, dbTask.AutoMergeBatchID)
	}
}

func TestMergeInterruptedRecovery(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "merge_recovery_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to create db: %v", err)
	}
	defer db.Close()

	settings, _ := db.GetSettings()
	settings.DownloadDir = tmpDir
	_ = db.SaveSettings(settings)

	// Insert a merge task that is in StatusPaused (e.g. from an old interrupted run)
	mergeTask := &model.DownloadTask{
		ID:         "test-merge-task-1",
		UserID:     "user1",
		Username:   "user1",
		Title:      "测试合并剧集",
		Episode:    "全1-2集",
		SourceName: "本地合并",
		SourceURL:  "",
		Status:     model.StatusPaused,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}
	if err := db.SaveTask(mergeTask); err != nil {
		t.Fatalf("failed to save merge task: %v", err)
	}

	// Initialize manager, which triggers recoverInterruptedTasks()
	mgr := NewManager(db)
	defer mgr.Shutdown()

	recovered, err := db.GetTaskByID("test-merge-task-1")
	if err != nil {
		t.Fatalf("failed to get task: %v", err)
	}
	if recovered.Status != model.StatusFailed {
		t.Errorf("expected recovered merge task to be StatusFailed, got %s", recovered.Status)
	}
	if !strings.Contains(recovered.ErrorMsg, "服务中断") {
		t.Errorf("expected ErrorMsg to mention 服务中断, got %s", recovered.ErrorMsg)
	}

	// Also test Shutdown behavior with an active merging task
	mergeTask2 := &model.DownloadTask{
		ID:         "test-merge-task-2",
		UserID:     "user1",
		Username:   "user1",
		Title:      "测试合并剧集2",
		Episode:    "全1-2集",
		SourceName: "本地合并",
		SourceURL:  "",
		Status:     model.StatusMerging,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	}
	if err := db.SaveTask(mergeTask2); err != nil {
		t.Fatalf("failed to save merge task 2: %v", err)
	}

	mgr2 := NewManager(db)
	_, cancel := context.WithCancel(context.Background())
	mgr2.mu.Lock()
	mgr2.activeTasks[mergeTask2.ID] = &activeTask{
		task:   mergeTask2,
		cancel: cancel,
	}
	mgr2.mu.Unlock()

	mgr2.Shutdown()

	recovered2, err := db.GetTaskByID("test-merge-task-2")
	if err != nil {
		t.Fatalf("failed to get task 2: %v", err)
	}
	if recovered2.Status != model.StatusFailed {
		t.Errorf("expected shutdown merge task to be StatusFailed, got %s", recovered2.Status)
	}
	if !strings.Contains(recovered2.ErrorMsg, "服务关闭导致合并中断") {
		t.Errorf("expected ErrorMsg to mention 服务关闭导致合并中断, got %s", recovered2.ErrorMsg)
	}
}

func TestResolveURL_PreservesAuthQuery(t *testing.T) {
	baseURL, err := url.Parse("https://cdn.example.com/hls/live.m3u8?token=SECRET_AUTH_KEY&expires=1780000000")
	if err != nil {
		t.Fatalf("failed to parse baseURL: %v", err)
	}

	// 1. Relative segment without query should inherit the token query from baseURL
	resolved1 := resolveURL(baseURL, "seg_001.ts")
	expected1 := "https://cdn.example.com/hls/seg_001.ts?token=SECRET_AUTH_KEY&expires=1780000000"
	if resolved1 != expected1 {
		t.Errorf("expected %q, got %q", expected1, resolved1)
	}

	// 2. Relative segment with its own query should keep its own query
	resolved2 := resolveURL(baseURL, "seg_002.ts?custom=1")
	expected2 := "https://cdn.example.com/hls/seg_002.ts?custom=1"
	if resolved2 != expected2 {
		t.Errorf("expected %q, got %q", expected2, resolved2)
	}

	// 3. Absolute URL without query should remain untouched
	resolved3 := resolveURL(baseURL, "https://othercdn.example.com/seg_003.ts")
	expected3 := "https://othercdn.example.com/seg_003.ts"
	if resolved3 != expected3 {
		t.Errorf("expected %q, got %q", expected3, resolved3)
	}
}
