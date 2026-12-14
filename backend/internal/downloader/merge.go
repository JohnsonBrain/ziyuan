package downloader

import (
	"context"
	"fmt"
	"log/slog"
	"os"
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

	m.controlMu.Lock()
	defer m.controlMu.Unlock()

	// Duplicate merge protection: check if an identical merge task for this user and title is already active or preparing
	lockKey := userID + ":" + title
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, fmt.Errorf("server is shutting down")
	}
	for _, at := range m.activeTasks {
		// at.task fields are guarded by at.mu, not m.mu. Locking order is always
		// m.mu -> at.mu (see speedTicker), so acquiring at.mu here is race-free.
		at.mu.Lock()
		match := at.task != nil && at.task.SourceURL == "" && at.task.Status == model.StatusMerging && at.task.UserID == userID && at.task.Title == title
		var existingTask *model.DownloadTask
		if match {
			snapshot := *at.task
			existingTask = &snapshot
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
	if err := os.MkdirAll(seriesDir, 0755); err != nil {
		return nil, err
	}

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
	reserved, err := seriesOutputStems(m.db, seriesDir, filepath.ToSlash(filepath.Join(cleanUser, cleanTitle)))
	if err != nil {
		return nil, err
	}
	outputPath = allocateOutputPath(outputPath, reserved)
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
	snapshot := *mergedTask
	m.activeTasks[mergedTaskID] = at
	m.jobWG.Add(1)
	m.mu.Unlock()

	m.broadcast(model.DownloadEvent{
		TaskID:             mergedTaskID,
		UserID:             userID,
		Title:              title,
		Episode:            snapshot.Episode,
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

	return &snapshot, nil
}
