package downloader

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type Merger struct {
	enableFFmpeg bool
	ffmpegPath   string
}

// ResolveFFmpegPath detects the optimal FFmpeg executable path.
// Priority:
// 1. Built-in/bundled binary in <execDir>/bin/ffmpeg(.exe) or ./bin/ffmpeg(.exe)
// 2. FFMPEG_PATH environment variable
// 3. System PATH via exec.LookPath
// 4. Configured custom path in database
// 5. Common fallback locations
func ResolveFFmpegPath(configured string) string {
	// 1. Check embedded/bundled binary relative to executable directory
	if execPath, err := os.Executable(); err == nil {
		execDir := filepath.Dir(execPath)
		for _, candidate := range []string{
			filepath.Join(execDir, "bin", "ffmpeg.exe"),
			filepath.Join(execDir, "bin", "ffmpeg"),
			filepath.Join(execDir, "ffmpeg.exe"),
			filepath.Join(execDir, "ffmpeg"),
		} {
			if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
				return candidate
			}
		}
	}

	// 2. Check bundled binary relative to current working directory
	for _, candidate := range []string{
		filepath.Join("bin", "ffmpeg.exe"),
		filepath.Join("bin", "ffmpeg"),
		"ffmpeg.exe",
		"ffmpeg",
	} {
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
			if abs, err := filepath.Abs(candidate); err == nil {
				return abs
			}
			return candidate
		}
	}

	// 3. Check environment variable FFMPEG_PATH
	if customPath := os.Getenv("FFMPEG_PATH"); customPath != "" {
		if fi, err := os.Stat(customPath); err == nil && !fi.IsDir() {
			return customPath
		}
	}

	// 4. Check system PATH
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		return path
	}

	// 5. Check configured path in database
	if configured != "" {
		if fi, err := os.Stat(configured); err == nil && !fi.IsDir() {
			return configured
		}
	}

	// 6. Common Windows fallback paths
	for _, fallback := range []string{
		`G:\Tools\FFmpeg\bin\ffmpeg.exe`,
		`C:\ffmpeg\bin\ffmpeg.exe`,
		`C:\Program Files\ffmpeg\bin\ffmpeg.exe`,
	} {
		if fi, err := os.Stat(fallback); err == nil && !fi.IsDir() {
			return fallback
		}
	}

	return ""
}

func NewMerger(enableFFmpeg bool, ffmpegPath string) *Merger {
	resolved := ResolveFFmpegPath(ffmpegPath)
	if resolved == "" {
		resolved = "ffmpeg"
	}
	return &Merger{
		enableFFmpeg: enableFFmpeg,
		ffmpegPath:   resolved,
	}
}

// sortSegmentsNatural extracts integer segment index to guarantee exact chronological order
// regardless of filename zero-padding width (e.g. 1.ts vs 10.ts, or 99999.ts vs 100000.ts)
func sortSegmentsNatural(files []string) {
	sort.Slice(files, func(i, j int) bool {
		baseI := strings.TrimSuffix(filepath.Base(files[i]), filepath.Ext(files[i]))
		baseJ := strings.TrimSuffix(filepath.Base(files[j]), filepath.Ext(files[j]))
		var numI, numJ int
		if _, errI := fmt.Sscanf(baseI, "%d", &numI); errI == nil {
			if _, errJ := fmt.Sscanf(baseJ, "%d", &numJ); errJ == nil {
				return numI < numJ
			}
		}
		return files[i] < files[j]
	})
}

// A fragment has no standalone MP4 header. Join each initialization section to
// its media fragments before giving the group to the FFmpeg concat demuxer.
func (m *Merger) playlistFiles(ctx context.Context, playlist *M3U8Playlist, dir string) ([]string, bool, error) {
	var files, group []string
	fragmented := false
	flush := func() error {
		if len(group) == 0 {
			return nil
		}
		path := filepath.Join(dir, fmt.Sprintf("group-%05d.mp4", len(files)))
		if err := m.mergeDirect(ctx, group, path); err != nil {
			return err
		}
		files = append(files, path)
		group = nil
		return nil
	}
	for _, seg := range playlist.Segments {
		path := filepath.Join(dir, fmt.Sprintf("%05d.ts", seg.Index))
		if seg.Initialization {
			if err := flush(); err != nil {
				return nil, false, err
			}
			fragmented = true
		}
		if fragmented {
			group = append(group, path)
		} else {
			files = append(files, path)
		}
	}
	err := flush()
	return files, fragmented, err
}

func (m *Merger) mergePlaylist(ctx context.Context, playlist *M3U8Playlist, dir, output string) (string, error) {
	video, fragmented, err := m.playlistFiles(ctx, playlist, dir)
	if err != nil {
		return "", err
	}
	var audio []string
	discontinuity := playlist.HasDiscontinuity
	if playlist.AudioPlaylist != nil {
		audio, _, err = m.playlistFiles(ctx, playlist.AudioPlaylist, filepath.Join(dir, "audio"))
		if err != nil {
			return "", err
		}
		discontinuity = discontinuity || playlist.AudioPlaylist.HasDiscontinuity
	}
	return m.mergeFiles(ctx, dir, output, video, audio, discontinuity, fragmented)
}

// MergeSegments merges TS segments into output file (MP4 if ffmpeg is available, or TS)
// Returns the actual final file path (with .mp4 or .ts extension)
func (m *Merger) MergeSegments(ctx context.Context, tempDir string, outputPath string, totalSegments int, hasDiscontinuity ...bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	files, err := filepath.Glob(filepath.Join(tempDir, "*.ts"))
	if err != nil || len(files) == 0 {
		return "", fmt.Errorf("no ts segments found in temp dir")
	}

	sortSegmentsNatural(files)

	// Resume accepts an existing segment when it is >= 512 bytes and not suspicious HTML,
	// so a truncated-but-large segment can survive a restart. Without this check the merge
	// happily produces a shorter video and marks the episode completed.
	if totalSegments > 0 && len(files) < totalSegments {
		return "", fmt.Errorf("segment count mismatch: expected %d, found %d (incomplete download)", totalSegments, len(files))
	}
	if totalSegments > 0 && len(files) > totalSegments {
		return "", fmt.Errorf("segment count mismatch: expected %d, found %d (stale segments)", totalSegments, len(files))
	}

	// Check if separate audio stream segments exist in tempDir/audio (#EXT-X-MEDIA:TYPE=AUDIO)
	audioDir := filepath.Join(tempDir, "audio")
	audioFiles, _ := filepath.Glob(filepath.Join(audioDir, "*.ts"))
	sortSegmentsNatural(audioFiles)
	return m.mergeFiles(ctx, tempDir, outputPath, files, audioFiles, len(hasDiscontinuity) > 0 && hasDiscontinuity[0], false)
}

func (m *Merger) mergeFiles(ctx context.Context, tempDir, outputPath string, files, audioFiles []string, discontinuity, fragmented bool) (string, error) {
	absOutputPath, err := filepath.Abs(outputPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(absOutputPath), 0755); err != nil {
		return "", err
	}
	if len(audioFiles) > 0 {
		if !m.enableFFmpeg {
			return "", fmt.Errorf("separate audio requires FFmpeg; enable it before retrying this download")
		}
		mp4Path := strings.TrimSuffix(absOutputPath, filepath.Ext(absOutputPath)) + ".mp4"
		err := m.mergeMuxWithFFmpeg(ctx, tempDir, files, audioFiles, mp4Path, discontinuity)
		if err == nil {
			if fi, sErr := os.Stat(mp4Path); sErr == nil && fi.Size() > 0 {
				slog.Info("merged video and separate audio with ffmpeg", "output", mp4Path, "bytes", fi.Size())
				_ = os.RemoveAll(tempDir)
				return mp4Path, nil
			}
			_ = os.Remove(mp4Path)
			err = fmt.Errorf("ffmpeg dual-stream mux output missing or empty (0 bytes)")
		}
		_ = os.Remove(mp4Path)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("ffmpeg dual-stream mux failed: %w", err)
	}

	// Try FFmpeg first if enabled
	if m.enableFFmpeg {
		mp4Path := strings.TrimSuffix(absOutputPath, filepath.Ext(absOutputPath)) + ".mp4"
		err := m.mergeWithFFmpeg(ctx, tempDir, files, mp4Path, discontinuity)
		if err == nil {
			if fi, sErr := os.Stat(mp4Path); sErr == nil && fi.Size() > 0 {
				slog.Info("merged successfully with ffmpeg", "output", mp4Path, "bytes", fi.Size())
				_ = os.RemoveAll(tempDir)
				return mp4Path, nil
			}
			_ = os.Remove(mp4Path)
			err = fmt.Errorf("ffmpeg merge output missing or empty (0 bytes)")
		}
		_ = os.Remove(mp4Path) // Clean up any partial output from failed FFmpeg attempt
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		slog.Warn("ffmpeg merge failed; falling back to direct binary concat", "error", err)
	}

	ext := ".ts"
	if fragmented {
		if len(files) != 1 {
			return "", fmt.Errorf("multiple MP4 initialization sections require successful FFmpeg remuxing")
		}
		ext = ".mp4"
	}
	tsPath := strings.TrimSuffix(absOutputPath, filepath.Ext(absOutputPath)) + ext
	err = m.mergeDirect(ctx, files, tsPath)
	if err != nil {
		_ = os.Remove(tsPath)
		return "", fmt.Errorf("direct merge failed: %w", err)
	}
	fi, sErr := os.Stat(tsPath)
	if sErr != nil || fi.Size() == 0 {
		_ = os.Remove(tsPath)
		return "", fmt.Errorf("direct binary concat output missing or empty (0 bytes)")
	}

	slog.Info("merged successfully with binary concat", "output", tsPath, "bytes", fi.Size())
	_ = os.RemoveAll(tempDir)
	return tsPath, nil
}

// EscapeFFmpegConcatPath escapes special characters (single quotes, backslashes)
func (m *Merger) mergeDirect(ctx context.Context, files []string, outPath string) (err error) {
	outFile, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := outFile.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(outPath) // Defensively delete corrupt incomplete binary concat output
		}
	}()

	buf := make([]byte, 1024*1024) // 1MB buffer

	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		inFile, inErr := os.Open(f)
		if inErr != nil {
			return inErr
		}
		_, copyErr := io.CopyBuffer(outFile, &contextReader{ctx: ctx, reader: inFile}, buf)
		inFile.Close()
		if copyErr != nil {
			return copyErr
		}
	}

	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
