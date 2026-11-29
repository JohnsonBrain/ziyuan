package downloader

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

// MergeSegments merges TS segments into output file (MP4 if ffmpeg is available, or TS)
// Returns the actual final file path (with .mp4 or .ts extension)
func (m *Merger) MergeSegments(tempDir string, outputPath string, totalSegments int, hasDiscontinuity ...bool) (string, error) {
	absOutputPath, _ := filepath.Abs(outputPath)
	outDir := filepath.Dir(absOutputPath)
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return "", fmt.Errorf("create output dir failed: %w", err)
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
		log.Printf("[Merger] %d segment files for %d expected segments in %s (merging extras)", len(files), totalSegments, tempDir)
	}

	discontinuity := len(hasDiscontinuity) > 0 && hasDiscontinuity[0]

	// Check if separate audio stream segments exist in tempDir/audio (#EXT-X-MEDIA:TYPE=AUDIO)
	audioDir := filepath.Join(tempDir, "audio")
	audioFiles, _ := filepath.Glob(filepath.Join(audioDir, "*.ts"))
	if len(audioFiles) > 0 {
		sortSegmentsNatural(audioFiles)
		if m.enableFFmpeg {
			mp4Path := strings.TrimSuffix(absOutputPath, filepath.Ext(absOutputPath)) + ".mp4"
			err := m.mergeMuxWithFFmpeg(tempDir, files, audioFiles, mp4Path, discontinuity)
			if err == nil {
				if fi, sErr := os.Stat(mp4Path); sErr == nil && fi.Size() > 0 {
					log.Printf("[Merger] Merged video and separate audio with FFmpeg to %s (%d bytes)", mp4Path, fi.Size())
					_ = os.RemoveAll(tempDir)
					return mp4Path, nil
				}
				_ = os.Remove(mp4Path)
				err = fmt.Errorf("ffmpeg dual-stream mux output missing or empty (0 bytes)")
			}
			_ = os.Remove(mp4Path)
			log.Printf("[Merger] FFmpeg dual-stream mux failed (%v), falling back to video-only merge", err)
		}
	}

	// Try FFmpeg first if enabled
	if m.enableFFmpeg {
		mp4Path := strings.TrimSuffix(absOutputPath, filepath.Ext(absOutputPath)) + ".mp4"
		err := m.mergeWithFFmpeg(tempDir, files, mp4Path, discontinuity)
		if err == nil {
			if fi, sErr := os.Stat(mp4Path); sErr == nil && fi.Size() > 0 {
				log.Printf("[Merger] Merged successfully with FFmpeg to %s (%d bytes)", mp4Path, fi.Size())
				_ = os.RemoveAll(tempDir)
				return mp4Path, nil
			}
			_ = os.Remove(mp4Path)
			err = fmt.Errorf("ffmpeg merge output missing or empty (0 bytes)")
		}
		_ = os.Remove(mp4Path) // Clean up any partial output from failed FFmpeg attempt
		log.Printf("[Merger] FFmpeg merge failed (%v), falling back to direct binary concat", err)
	}

	// Fallback: Direct binary concat to .ts
	tsPath := strings.TrimSuffix(absOutputPath, filepath.Ext(absOutputPath)) + ".ts"
	err = m.mergeDirect(files, tsPath)
	if err != nil {
		_ = os.Remove(tsPath)
		return "", fmt.Errorf("direct merge failed: %w", err)
	}
	fi, sErr := os.Stat(tsPath)
	if sErr != nil || fi.Size() == 0 {
		_ = os.Remove(tsPath)
		return "", fmt.Errorf("direct binary concat output missing or empty (0 bytes)")
	}

	log.Printf("[Merger] Merged successfully with binary concat to %s (%d bytes)", tsPath, fi.Size())
	_ = os.RemoveAll(tempDir)
	return tsPath, nil
}

// EscapeFFmpegConcatPath escapes special characters (single quotes, backslashes)
// in a file path for an FFmpeg concat demuxer script file.
func EscapeFFmpegConcatPath(p string) string {
	slashPath := filepath.ToSlash(p)
	// In FFmpeg concat demuxer syntax, single quotes must be escaped as '\''
	return strings.ReplaceAll(slashPath, "'", "'\\''")
}

func (m *Merger) mergeWithFFmpeg(tempDir string, files []string, mp4Path string, hasDiscontinuity bool) error {
	listPath := filepath.Join(tempDir, "filelist.txt")
	var sb strings.Builder
	for _, f := range files {
		cleanName := filepath.Base(f)
		sb.WriteString(fmt.Sprintf("file '%s'\n", EscapeFFmpegConcatPath(cleanName)))
	}

	if err := os.WriteFile(listPath, []byte(sb.String()), 0644); err != nil {
		return err
	}

	absMp4Path, _ := filepath.Abs(mp4Path)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	fflags := "+genpts"
	if hasDiscontinuity {
		fflags = "+genpts+igndts"
	}

	// 1. Try stream copy with aac_adtstoasc bitstream filter + faststart + monotonic timestamp smoothing
	args1 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist.txt",
		"-c", "copy",
		"-bsf:a", "aac_adtstoasc",
		"-fflags", fflags,
		"-avoid_negative_ts", "make_zero",
	}
	if hasDiscontinuity {
		args1 = append(args1, "-max_interleave_delta", "0")
	}
	args1 = append(args1, "-movflags", "+faststart", "-y", absMp4Path)

	cmd := exec.CommandContext(ctx, m.ffmpegPath, args1...)
	cmd.Dir = tempDir

	output, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}

	if ctx.Err() != nil {
		return fmt.Errorf("ffmpeg concat timed out after 15 minutes: %w", ctx.Err())
	}

	// 2. Fallback: stream copy without bitstream filter (+faststart)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel2()

	args2 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist.txt",
		"-c", "copy",
		"-fflags", fflags,
		"-avoid_negative_ts", "make_zero",
	}
	if hasDiscontinuity {
		args2 = append(args2, "-max_interleave_delta", "0")
	}
	args2 = append(args2, "-movflags", "+faststart", "-y", absMp4Path)

	cmd2 := exec.CommandContext(ctx2, m.ffmpegPath, args2...)
	cmd2.Dir = tempDir

	output2, err2 := cmd2.CombinedOutput()
	if err2 == nil {
		return nil
	}

	if ctx2.Err() != nil {
		return fmt.Errorf("ffmpeg concat fallback timed out after 15 minutes: %w", ctx2.Err())
	}

	// 3. Fallback: Stream-copy video and re-encode audio to unified AAC stereo 44.1kHz (fixes audio sample rate/channel variations)
	ctx3, cancel3 := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel3()

	args3 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist.txt",
		"-c:v", "copy",
		"-c:a", "aac",
		"-ar", "44100",
		"-ac", "2",
		"-fflags", fflags,
		"-avoid_negative_ts", "make_zero",
	}
	if hasDiscontinuity {
		args3 = append(args3, "-max_interleave_delta", "0")
	}
	args3 = append(args3, "-movflags", "+faststart", "-y", absMp4Path)

	cmd3 := exec.CommandContext(ctx3, m.ffmpegPath, args3...)
	cmd3.Dir = tempDir

	output3, err3 := cmd3.CombinedOutput()
	if err3 == nil {
		log.Printf("[Merger] Merged successfully with audio transcode fallback to %s", absMp4Path)
		return nil
	}

	if ctx3.Err() != nil {
		return fmt.Errorf("ffmpeg concat audio fallback timed out after 15 minutes: %w", ctx3.Err())
	}

	return fmt.Errorf("ffmpeg concat failed: %v (bsf: %s; direct: %s; audio_fallback: %s)", err3, string(output), string(output2), string(output3))
}

func (m *Merger) mergeMuxWithFFmpeg(tempDir string, videoFiles []string, audioFiles []string, mp4Path string, hasDiscontinuity bool) error {
	videoListPath := filepath.Join(tempDir, "filelist_video.txt")
	var sbVideo strings.Builder
	for _, f := range videoFiles {
		cleanName := filepath.Base(f)
		sbVideo.WriteString(fmt.Sprintf("file '%s'\n", EscapeFFmpegConcatPath(cleanName)))
	}
	if err := os.WriteFile(videoListPath, []byte(sbVideo.String()), 0644); err != nil {
		return err
	}

	audioListPath := filepath.Join(tempDir, "filelist_audio.txt")
	var sbAudio strings.Builder
	for _, f := range audioFiles {
		relPath := filepath.ToSlash(filepath.Join("audio", filepath.Base(f)))
		sbAudio.WriteString(fmt.Sprintf("file '%s'\n", EscapeFFmpegConcatPath(relPath)))
	}
	if err := os.WriteFile(audioListPath, []byte(sbAudio.String()), 0644); err != nil {
		return err
	}

	absMp4Path, _ := filepath.Abs(mp4Path)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	fflags := "+genpts"
	if hasDiscontinuity {
		fflags = "+genpts+igndts"
	}

	// 1. Try stream copy for both video and audio with aac_adtstoasc bitstream filter
	args1 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_video.txt",
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_audio.txt",
		"-map", "0:v:0?",
		"-map", "1:a:0?",
		"-c:v", "copy",
		"-c:a", "copy",
		"-bsf:a", "aac_adtstoasc",
		"-fflags", fflags,
		"-avoid_negative_ts", "make_zero",
	}
	if hasDiscontinuity {
		args1 = append(args1, "-max_interleave_delta", "0")
	}
	args1 = append(args1, "-movflags", "+faststart", "-y", absMp4Path)

	cmd1 := exec.CommandContext(ctx, m.ffmpegPath, args1...)
	cmd1.Dir = tempDir
	if _, err := cmd1.CombinedOutput(); err == nil {
		return nil
	}

	// 2. Fallback: stream copy without bitstream filter
	args2 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_video.txt",
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_audio.txt",
		"-map", "0:v:0?",
		"-map", "1:a:0?",
		"-c:v", "copy",
		"-c:a", "copy",
		"-fflags", fflags,
		"-avoid_negative_ts", "make_zero",
	}
	if hasDiscontinuity {
		args2 = append(args2, "-max_interleave_delta", "0")
	}
	args2 = append(args2, "-movflags", "+faststart", "-y", absMp4Path)

	cmd2 := exec.CommandContext(ctx, m.ffmpegPath, args2...)
	cmd2.Dir = tempDir
	if _, err := cmd2.CombinedOutput(); err == nil {
		return nil
	}

	// 3. Fallback: Stream copy video, transcode audio to standard AAC stereo
	args3 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_video.txt",
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_audio.txt",
		"-map", "0:v:0?",
		"-map", "1:a:0?",
		"-c:v", "copy",
		"-c:a", "aac",
		"-ar", "44100",
		"-ac", "2",
		"-fflags", fflags,
		"-avoid_negative_ts", "make_zero",
	}
	if hasDiscontinuity {
		args3 = append(args3, "-max_interleave_delta", "0")
	}
	args3 = append(args3, "-movflags", "+faststart", "-y", absMp4Path)

	cmd3 := exec.CommandContext(ctx, m.ffmpegPath, args3...)
	cmd3.Dir = tempDir
	out3, err3 := cmd3.CombinedOutput()
	if err3 == nil {
		return nil
	}
	return fmt.Errorf("ffmpeg dual-stream mux failed: %v (details: %s)", err3, string(out3))
}

func (m *Merger) mergeDirect(files []string, outPath string) (err error) {
	outFile, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer func() {
		outFile.Close()
		if err != nil {
			_ = os.Remove(outPath) // Defensively delete corrupt incomplete binary concat output
		}
	}()

	buf := make([]byte, 1024*1024) // 1MB buffer

	for _, f := range files {
		inFile, inErr := os.Open(f)
		if inErr != nil {
			return inErr
		}
		_, copyErr := io.CopyBuffer(outFile, inFile, buf)
		inFile.Close()
		if copyErr != nil {
			return copyErr
		}
	}

	return nil
}
