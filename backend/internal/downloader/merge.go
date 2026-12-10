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

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
)

// MergeEpisodes merges multiple downloaded episodes of a series in order into a single MP4 video
func (m *Manager) MergeEpisodes(title string, taskIDs []string, customOutputName, userID, username string) (*model.DownloadTask, error) {
	settings, err := m.db.GetSettings()
	if err != nil {
		return nil, err
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		return nil, err
	}

	if len(taskIDs) < 2 {
		return nil, fmt.Errorf("至少需要选择 2 集才能进行合并不重复拼接")
	}

	ffmpegPath := ResolveFFmpegPath(settings.FFmpegPath)
	if ffmpegPath == "" {
		return nil, fmt.Errorf("未检测到 FFmpeg 可执行程序，请在系统环境变量或系统设置中配置 FFmpeg 路径后重试")
	}

	// Duplicate merge protection: check if an identical merge task for this user and title is already active or preparing
	lockKey := userID + ":" + title
	m.mu.Lock()
	for _, at := range m.activeTasks {
		// at.task fields are guarded by at.mu, not m.mu. Locking order is always
		// m.mu -> at.mu (see speedTicker), so acquiring at.mu here is race-free.
		at.mu.Lock()
		match := at.task != nil && at.task.Status == model.StatusMerging && at.task.UserID == userID && at.task.Title == title
		var existingTask *model.DownloadTask
		if match {
			existingTask = at.task
		}
		at.mu.Unlock()
		if match {
			m.mu.Unlock()
			slog.Info("merge task already in progress; reusing existing task", "title", title, "task_id", existingTask.ID)
			return existingTask, nil
		}
	}
	if _, preparing := m.mergingTitles[lockKey]; preparing {
		m.mu.Unlock()
		return nil, fmt.Errorf("该剧集「%s」的合并任务正在准备中，请勿重复触发", title)
	}
	m.mergingTitles[lockKey] = struct{}{}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.mergingTitles, lockKey)
		m.mu.Unlock()
	}()

	cleanTitle := sanitizeFilename(title)
	if cleanTitle == "" {
		cleanTitle = "未命名影视"
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = cleanTitle
	}
	cleanUser := sanitizeFilename(username)
	if cleanUser == "" {
		cleanUser = "default"
	}

	seriesDir := filepath.Join(settings.DownloadDir, cleanUser, cleanTitle)
	_ = os.MkdirAll(seriesDir, 0755)

	if strings.TrimSpace(customOutputName) == "" {
		customOutputName = fmt.Sprintf("%s - 全集合并.mp4", cleanTitle)
	}
	cleanOutputName := sanitizeFilename(customOutputName)
	cleanOutputName = strings.TrimLeft(cleanOutputName, "./\\ ")
	if cleanOutputName == "" {
		cleanOutputName = fmt.Sprintf("%s - 全集合并.mp4", cleanTitle)
	}
	if !strings.HasSuffix(strings.ToLower(cleanOutputName), ".mp4") && !strings.HasSuffix(strings.ToLower(cleanOutputName), ".ts") {
		cleanOutputName += ".mp4"
	}

	outputPath := filepath.Join(seriesDir, cleanOutputName)
	outputPath = EnsureUniqueFilePath(outputPath)
	cleanOutputName = filepath.Base(outputPath)

	var filePaths []string
	var totalBytes int64
	for _, id := range taskIDs {
		t, err := m.db.GetTaskByID(id)
		if err != nil {
			return nil, fmt.Errorf("找不到任务记录: %s", id)
		}
		// Defense in depth for the autonomous auto-merge path: task IDs there come from
		// a client-supplied batch id, so verify every episode really belongs to the user
		// the merged file is written for. The manual endpoint already checks ownership.
		if userID != "" && t.UserID != "" && t.UserID != userID {
			return nil, fmt.Errorf("分集 '%s - %s' 不属于当前用户，无法合并", t.Title, t.Episode)
		}
		if t.Status != model.StatusCompleted {
			return nil, fmt.Errorf("分集 '%s - %s' 尚未下载完成 (当前状态: %s)", t.Title, t.Episode, t.Status)
		}
		realPath, size, err := m.findTaskVideoFile(t)
		if err != nil {
			return nil, err
		}
		totalBytes += size
		filePaths = append(filePaths, realPath)
	}

	// Create temp directory for concat list
	tempConcatDir := filepath.Join(settings.DownloadDir, ".temp", "merge_"+uuid.New().String()[:8])
	_ = os.MkdirAll(tempConcatDir, 0755)

	concatTxt := filepath.Join(tempConcatDir, "concat.txt")
	var sb strings.Builder
	for _, fp := range filePaths {
		abs, _ := filepath.Abs(fp)
		sb.WriteString(fmt.Sprintf("file '%s'\n", EscapeFFmpegConcatPath(abs)))
	}
	if err := os.WriteFile(concatTxt, []byte(sb.String()), 0644); err != nil {
		_ = os.RemoveAll(tempConcatDir)
		return nil, fmt.Errorf("生成合并清单文件失败: %w", err)
	}

	mergedTaskID := uuid.New().String()
	relPath := filepath.ToSlash(filepath.Join(cleanUser, cleanTitle, cleanOutputName))
	mergedTask := &model.DownloadTask{
		ID:                 mergedTaskID,
		UserID:             userID,
		Username:           username,
		Title:              title,
		Episode:            fmt.Sprintf("【全集合并】共%d集", len(taskIDs)),
		SourceName:         "本地合并",
		SourceURL:          "",
		FilePath:           outputPath,
		RelativePath:       relPath,
		TempDir:            tempConcatDir,
		Status:             model.StatusMerging,
		TotalSegments:      len(taskIDs),
		DownloadedSegments: 0,
		TotalBytes:         totalBytes,
		Progress:           0.0,
		CreatedAt:          time.Now(),
		UpdatedAt:          time.Now(),
	}

	if err := m.db.SaveTask(mergedTask); err != nil {
		_ = os.RemoveAll(tempConcatDir)
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	at := &activeTask{
		task:   mergedTask,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		cancel()
		_ = os.RemoveAll(tempConcatDir)
		if err := m.db.DeleteTask(mergedTaskID); err != nil {
			slog.Warn("failed to delete unstarted merge task", "task_id", mergedTaskID, "error", err)
		}
		return nil, fmt.Errorf("server is shutting down, merge task was not started")
	}
	m.activeTasks[mergedTaskID] = at
	m.jobWG.Add(1)
	m.mu.Unlock()

	m.broadcast(model.DownloadEvent{
		TaskID:             mergedTaskID,
		UserID:             userID,
		Title:              title,
		Episode:            mergedTask.Episode,
		Status:             model.StatusMerging,
		Progress:           0.0,
		DownloadedSegments: 0,
		TotalSegments:      len(taskIDs),
		TotalBytes:         totalBytes,
	})

	go func() {
		defer m.jobWG.Done()
		m.runMergeJob(ctx, at, ffmpegPath, tempConcatDir, outputPath, totalBytes)
	}()

	return mergedTask, nil
}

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
