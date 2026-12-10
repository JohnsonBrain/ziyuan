package downloader

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	"ziyuan-backend/internal/model"
)

func (m *Manager) runMergeJob(ctx context.Context, at *activeTask, ffmpegPath, tempConcatDir, outputPath string, totalBytes int64) {
	task := at.task
	defer func() {
		defer func() {
			if at != nil && at.done != nil {
				select {
				case <-at.done:
				default:
					close(at.done)
				}
			}
		}()

		_ = os.RemoveAll(tempConcatDir)
		at.mu.Lock()
		isCompleted := (task.Status == model.StatusCompleted)
		at.mu.Unlock()
		if !isCompleted {
			_ = os.Remove(outputPath)
		}
		m.mu.Lock()
		delete(m.activeTasks, task.ID)
		_, isDeleted := m.deletedTasks[task.ID]
		m.mu.Unlock()

		if isDeleted {
			m.TriggerSchedule()
			return
		}

		// Guard: If task was cancelled and deleted from database, do not re-insert or broadcast
		existing, _ := m.db.GetTaskByID(task.ID)
		if existing == nil {
			m.TriggerSchedule()
			return
		}
		if existing.Status == model.StatusPending && (task.Status == model.StatusPaused || task.Status == model.StatusFailed) {
			m.TriggerSchedule()
			return
		}

		at.mu.Lock()
		m.saveTask(task)
		event := model.DownloadEvent{
			TaskID:             task.ID,
			UserID:             task.UserID,
			Title:              task.Title,
			Episode:            task.Episode,
			Status:             task.Status,
			Progress:           task.Progress,
			DownloadedSegments: task.DownloadedSegments,
			TotalSegments:      task.TotalSegments,
			TotalBytes:         task.TotalBytes,
			ErrorMsg:           task.ErrorMsg,
		}
		at.mu.Unlock()
		m.broadcast(event)
		m.TriggerSchedule()
	}()

	setFailed := func(msg string) {
		at.mu.Lock()
		if task.Status != model.StatusPaused {
			task.Status = model.StatusFailed
			task.ErrorMsg = msg
		}
		at.mu.Unlock()
	}

	absOutputPath, _ := filepath.Abs(outputPath)

	// Acquire exclusive merge slot to protect disk I/O and CPU
	select {
	case m.mergeSem <- struct{}{}:
		defer func() { <-m.mergeSem }()
	case <-ctx.Done():
		setFailed("合并任务已取消")
		return
	}

	// 1. Try fast stream copy concat with aac_adtstoasc bitstream filter + faststart for instant streaming + smooth timestamps
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-f", "concat",
		"-safe", "0",
		"-i", "concat.txt",
		"-c", "copy",
		"-bsf:a", "aac_adtstoasc",
		"-fflags", "+genpts",
		"-avoid_negative_ts", "make_zero",
		"-movflags", "+faststart",
		"-y",
		absOutputPath,
	)
	cmd.Dir = tempConcatDir
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			setFailed("合并任务已取消")
			return
		}
		slog.Warn("ffmpeg direct copy with bsf failed; trying plain copy", "error", err, "output", string(output))
		// 2. Try copy without bitstream filter (+faststart)
		cmd2 := exec.CommandContext(ctx, ffmpegPath,
			"-f", "concat",
			"-safe", "0",
			"-i", "concat.txt",
			"-c", "copy",
			"-fflags", "+genpts",
			"-avoid_negative_ts", "make_zero",
			"-movflags", "+faststart",
			"-y",
			absOutputPath,
		)
		cmd2.Dir = tempConcatDir
		output2, err2 := cmd2.CombinedOutput()
		if err2 != nil {
			if ctx.Err() != nil {
				setFailed("合并任务已取消")
				return
			}
			slog.Warn("ffmpeg plain copy failed; trying audio remux", "error", err2, "output", string(output2))
			// 3. Fallback: Remux audio to AAC with unified stereo 44.1kHz sample rate (+faststart)
			cmd3 := exec.CommandContext(ctx, ffmpegPath,
				"-f", "concat",
				"-safe", "0",
				"-i", "concat.txt",
				"-c:v", "copy",
				"-c:a", "aac",
				"-ar", "44100",
				"-ac", "2",
				"-fflags", "+genpts",
				"-avoid_negative_ts", "make_zero",
				"-movflags", "+faststart",
				"-y",
				absOutputPath,
			)
			cmd3.Dir = tempConcatDir
			output3, err3 := cmd3.CombinedOutput()
			if err3 != nil {
				if ctx.Err() != nil {
					setFailed("合并任务已取消")
					return
				}
				slog.Warn("ffmpeg audio remux failed; trying transcode fallback", "error", err3, "output", string(output3))
				// 4. Ultimate Fallback: Re-encode video and audio (libx264 + aac) to guarantee compatibility across mixed codecs/resolutions
				cmd4 := exec.CommandContext(ctx, ffmpegPath,
					"-f", "concat",
					"-safe", "0",
					"-i", "concat.txt",
					"-c:v", "libx264",
					"-preset", "veryfast",
					"-crf", "23",
					"-c:a", "aac",
					"-ar", "44100",
					"-ac", "2",
					"-pix_fmt", "yuv420p",
					"-movflags", "+faststart",
					"-y",
					absOutputPath,
				)
				cmd4.Dir = tempConcatDir
				output4, err4 := cmd4.CombinedOutput()
				if err4 != nil {
					if ctx.Err() != nil {
						setFailed("合并任务已取消")
						return
					}
					setFailed(fmt.Sprintf("FFmpeg 剧集合并失败: %v, 日志: %s", err4, string(output4)))
					return
				}
			}
		}
	}

	fi, statErr := os.Stat(outputPath)
	if statErr != nil || fi == nil || fi.Size() == 0 {
		_ = os.Remove(outputPath)
		setFailed("合并失败: 最终生成的全集文件不存在或为空 (0 字节)")
		return
	}
	finalBytes := fi.Size()

	at.mu.Lock()
	task.Status = model.StatusCompleted
	task.Progress = 100.0
	task.DownloadedSegments = task.TotalSegments
	task.TotalBytes = finalBytes
	task.TempDir = ""
	at.mu.Unlock()

	slog.Info("merge completed", "segments", task.TotalSegments, "output", outputPath, "bytes", finalBytes)
}
