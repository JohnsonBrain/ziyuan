package downloader

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// in a file path for an FFmpeg concat demuxer script file.
func EscapeFFmpegConcatPath(p string) string {
	slashPath := filepath.ToSlash(p)
	// In FFmpeg concat demuxer syntax, single quotes must be escaped as '\''
	return strings.ReplaceAll(slashPath, "'", "'\\''")
}

func (m *Merger) mergeWithFFmpeg(parent context.Context, tempDir string, files []string, mp4Path string, hasDiscontinuity bool) error {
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

	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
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
	ctx2, cancel2 := context.WithTimeout(parent, 15*time.Minute)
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
	ctx3, cancel3 := context.WithTimeout(parent, 15*time.Minute)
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
		slog.Info("merged successfully with audio transcode fallback", "output", absMp4Path)
		return nil
	}

	if ctx3.Err() != nil {
		return fmt.Errorf("ffmpeg concat audio fallback timed out after 15 minutes: %w", ctx3.Err())
	}

	return fmt.Errorf("ffmpeg concat failed: %v (bsf: %s; direct: %s; audio_fallback: %s)", err3, string(output), string(output2), string(output3))
}

func (m *Merger) mergeMuxWithFFmpeg(parent context.Context, tempDir string, videoFiles []string, audioFiles []string, mp4Path string, hasDiscontinuity bool) error {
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
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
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
		"-map", "0:v:0",
		"-map", "1:a:0",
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
	if ctx.Err() != nil {
		return ctx.Err()
	}

	// 2. Fallback: stream copy without bitstream filter
	args2 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_video.txt",
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_audio.txt",
		"-map", "0:v:0",
		"-map", "1:a:0",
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
	if ctx.Err() != nil {
		return ctx.Err()
	}

	// 3. Fallback: Stream copy video, transcode audio to standard AAC stereo
	args3 := []string{
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_video.txt",
		"-f", "concat",
		"-safe", "0",
		"-i", "filelist_audio.txt",
		"-map", "0:v:0",
		"-map", "1:a:0",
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
