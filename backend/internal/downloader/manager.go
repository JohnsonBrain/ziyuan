package downloader

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/google/uuid"
)

type activeTask struct {
	task        *model.DownloadTask
	cancel      context.CancelFunc
	done        chan struct{}
	recentBytes int64
	mu          sync.Mutex
}

type Manager struct {
	db               *storage.DB
	httpClient       *http.Client
	activeTasks      map[string]*activeTask
	mu               sync.RWMutex
	eventChans       map[chan model.DownloadEvent]struct{}
	chanMu           sync.RWMutex
	closing          bool
	speedLimiter     *SpeedLimiter
	autoRetryCounts  map[string]int
	retryWaitUntil   map[string]time.Time
	scheduleTrigger  chan struct{}
	mergeSem         chan struct{}
	deletedTasks     map[string]struct{}
	autoMergeRetries map[string]int
	mergingTitles    map[string]struct{}
	retryTimer       *time.Timer
	stopCh           chan struct{}
	stopOnce         sync.Once
	jobWG            sync.WaitGroup
	bgWG             sync.WaitGroup
}

func NewManager(db *storage.DB) *Manager {
	settings, _ := db.GetSettings()
	var bps int64
	if settings.MaxDownloadSpeedMB > 0 {
		bps = int64(settings.MaxDownloadSpeedMB * 1024 * 1024)
	}

	m := &Manager{
		db:               db,
		httpClient:       &http.Client{Transport: defaultDownloadTransport, Timeout: 20 * time.Second},
		activeTasks:      make(map[string]*activeTask),
		eventChans:       make(map[chan model.DownloadEvent]struct{}),
		speedLimiter:     NewSpeedLimiter(bps),
		autoRetryCounts:  make(map[string]int),
		retryWaitUntil:   make(map[string]time.Time),
		scheduleTrigger:  make(chan struct{}, 1),
		mergeSem:         make(chan struct{}, 1),
		deletedTasks:     make(map[string]struct{}),
		autoMergeRetries: make(map[string]int),
		mergingTitles:    make(map[string]struct{}),
		stopCh:           make(chan struct{}),
	}

	// Startup recovery: mark any interrupted tasks as paused
	m.recoverInterruptedTasks()

	m.bgWG.Add(3)
	go func() { defer m.bgWG.Done(); m.speedTicker() }()
	go func() { defer m.bgWG.Done(); m.scheduleWorker() }()
	go func() { defer m.bgWG.Done(); m.startOrphanTempCleaner() }()
	return m
}

// isClosing returns the manager shutdown flag under lock to avoid data races.
func (m *Manager) isClosing() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.closing
}

// SetSpeedLimit dynamically updates global download rate limit in MB/s (0 = unlimited)
func (m *Manager) SetSpeedLimit(speedMB float64) {
	if m == nil || m.speedLimiter == nil {
		return
	}
	// Clamp before converting: an out-of-range float→int64 conversion produces a
	// garbage (often negative) rate and silently disables the limiter.
	if speedMB > 10000 {
		speedMB = 10000
	}
	var bps int64
	if speedMB > 0 {
		bps = int64(speedMB * 1024 * 1024)
	}
	m.speedLimiter.SetRate(bps)
	log.Printf("[Downloader] Global speed limit updated to: %.2f MB/s (bytesPerSec: %d)", speedMB, bps)
}

func (m *Manager) recoverInterruptedTasks() {
	tasks, err := m.db.GetAllTasks()
	if err != nil {
		return
	}
	settings, _ := m.db.GetSettings()
	for _, t := range tasks {
		if t.Status == model.StatusDownloading || t.Status == model.StatusMerging || (t.Status == model.StatusPaused && (t.SourceName == "本地合并" || t.SourceURL == "")) {
			if t.SourceName == "本地合并" || t.SourceURL == "" {
				t.Status = model.StatusFailed
				t.ErrorMsg = "全集合并由于服务中断，请在已完成分集中重新发起合并"
				t.SpeedBytesSec = 0
			} else {
				t.Status = model.StatusPaused
			}
			_ = m.db.SaveTask(t)
			log.Printf("[Downloader] Recovered interrupted task: %s - %s (status: %s)", t.Title, t.Episode, t.Status)
		} else if t.Status == model.StatusCompleted {
			// Auto-sync real file path if .mp4 was recorded but only .ts exists
			if _, err := os.Stat(t.FilePath); err != nil {
				if realPath, _, err := m.findTaskVideoFile(t); err == nil {
					t.FilePath = realPath
					absBase, _ := filepath.Abs(settings.DownloadDir)
					if rel, err := filepath.Rel(absBase, realPath); err == nil {
						t.RelativePath = filepath.ToSlash(rel)
					}
					_ = m.db.SaveTask(t)
				}
			}
		}
	}

	// Clean up any stale merge temporary folders from interrupted merge jobs
	if matches, err := filepath.Glob(filepath.Join(settings.DownloadDir, ".temp", "merge_*")); err == nil {
		for _, mFolder := range matches {
			_ = os.RemoveAll(mFolder)
			log.Printf("[Downloader] Cleaned up stale merge temp dir: %s", mFolder)
		}
	}
}

// findTaskVideoFile locates the actual on-disk video file (.mp4, .ts, .mkv, .webm, etc.), handling relative/absolute discrepancies
func (m *Manager) findTaskVideoFile(t *model.DownloadTask) (string, int64, error) {
	settings, _ := m.db.GetSettings()
	exts := []string{".mp4", ".ts", ".mkv", ".webm", ".mov", ".flv", ".avi", ".m4v"}
	var candidates []string

	if t.FilePath != "" {
		candidates = append(candidates, t.FilePath)
		base := strings.TrimSuffix(t.FilePath, filepath.Ext(t.FilePath))
		for _, ext := range exts {
			candidates = append(candidates, base+ext)
		}
	}
	if t.RelativePath != "" && settings.DownloadDir != "" {
		fullRel := filepath.Join(settings.DownloadDir, t.RelativePath)
		candidates = append(candidates, fullRel)
		baseRel := filepath.Join(settings.DownloadDir, strings.TrimSuffix(t.RelativePath, filepath.Ext(t.RelativePath)))
		for _, ext := range exts {
			candidates = append(candidates, baseRel+ext)
		}
	}

	for _, p := range candidates {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err == nil {
			if fi, err := os.Stat(abs); err == nil && fi.Size() > 0 && !fi.IsDir() {
				if t.FilePath != abs {
					t.FilePath = abs
					absBase, _ := filepath.Abs(settings.DownloadDir)
					cleanRel, err := filepath.Rel(absBase, abs)
					if err == nil {
						t.RelativePath = filepath.ToSlash(cleanRel)
					}
					_ = m.db.SaveTask(t)
				}
				return abs, fi.Size(), nil
			}
		}
	}
	return "", 0, fmt.Errorf("分集 '%s' 的本地视频文件不存在: %s", t.Episode, t.FilePath)
}

// SubscribeEvents registers a channel to receive real-time download progress events
func (m *Manager) SubscribeEvents() chan model.DownloadEvent {
	m.chanMu.Lock()
	defer m.chanMu.Unlock()

	ch := make(chan model.DownloadEvent, 64)
	m.eventChans[ch] = struct{}{}
	return ch
}

// UnsubscribeEvents removes an event subscription channel
func (m *Manager) UnsubscribeEvents(ch chan model.DownloadEvent) {
	m.chanMu.Lock()
	defer m.chanMu.Unlock()

	delete(m.eventChans, ch)
	close(ch)
}

// GetActiveTaskCount returns the number of tasks currently in active execution (downloading or merging)
func (m *Manager) GetActiveTaskCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.activeTasks)
}

func (m *Manager) broadcast(event model.DownloadEvent) {
	m.chanMu.RLock()
	defer m.chanMu.RUnlock()

	for ch := range m.eventChans {
		select {
		case ch <- event:
		default:
		}
	}
}

// speedTicker calculates download speed every second, pushes real-time updates, and debounces DB persistence
func (m *Manager) speedTicker() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	tickCount := 0

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
		}
		tickCount++
		m.mu.Lock()
		var eventsToBroadcast []model.DownloadEvent
		var tasksToPersist []*model.DownloadTask

		for id, at := range m.activeTasks {
			at.mu.Lock()
			status := at.task.Status
			if status != model.StatusDownloading {
				at.mu.Unlock()
				continue
			}

			diff := atomic.SwapInt64(&at.recentBytes, 0)
			prevSpeed := at.task.SpeedBytesSec
			// EWMA (Exponential Weighted Moving Average) smoothing:
			// prevents abrupt speed spikes and sudden 0 B/s dropouts on connection handshakes
			var smoothSpeed int64
			if prevSpeed <= 0 {
				smoothSpeed = diff
			} else if diff == 0 {
				smoothSpeed = int64(float64(prevSpeed) * 0.45)
			} else {
				smoothSpeed = int64(float64(diff)*0.7 + float64(prevSpeed)*0.3)
			}
			at.task.SpeedBytesSec = smoothSpeed
			progress := at.task.Progress
			downloadedSegs := at.task.DownloadedSegments
			totalSegs := at.task.TotalSegments
			totalBytes := at.task.TotalBytes
			userID := at.task.UserID
			title := at.task.Title
			episode := at.task.Episode

			// Debounce persistence: write to DB every 5 seconds while active to avoid SQLite lock contention.
			// Metrics only: status is intentionally not persisted by the ticker.
			var taskCopy model.DownloadTask
			persist := tickCount%5 == 0
			if persist {
				taskCopy = *at.task
			}
			at.mu.Unlock()

			var speedFormatted string
			if smoothSpeed >= 1024*1024 {
				speedFormatted = fmt.Sprintf("%.2f MB/s", float64(smoothSpeed)/(1024*1024))
			} else if smoothSpeed >= 1024 {
				speedFormatted = fmt.Sprintf("%.1f KB/s", float64(smoothSpeed)/1024)
			} else if smoothSpeed > 0 {
				speedFormatted = fmt.Sprintf("%d B/s", smoothSpeed)
			} else {
				speedFormatted = "0 B/s"
			}

			eventsToBroadcast = append(eventsToBroadcast, model.DownloadEvent{
				TaskID:             id,
				UserID:             userID,
				Title:              title,
				Episode:            episode,
				Status:             status,
				Progress:           progress,
				SpeedFormatted:     speedFormatted,
				SpeedBytesSec:      smoothSpeed,
				DownloadedSegments: downloadedSegs,
				TotalSegments:      totalSegs,
				TotalBytes:         totalBytes,
			})

			if persist {
				tasksToPersist = append(tasksToPersist, &taskCopy)
			}
		}
		m.mu.Unlock()

		// Broadcast outside of m.mu lock to prevent holding the manager lock during channel sends
		for _, ev := range eventsToBroadcast {
			m.broadcast(ev)
		}

		// Perform atomic batch DB writes outside m.mu lock to prevent holding the manager lock
		if len(tasksToPersist) > 0 {
			_ = m.db.BatchUpdateTaskMetrics(tasksToPersist)
		}
	}
}

// CreateTask creates and queues a new download task inside a user-isolated series folder
func (m *Manager) CreateTask(title, episode, sourceName, sourceURL, userID, username string) (*model.DownloadTask, error) {
	// Deduplicate: if an active task (pending, downloading, merging) already exists for this episode, reuse it
	if existing, _ := m.db.GetActiveTaskByUserTitleEpisode(userID, title, episode); existing != nil {
		return existing, nil
	}

	settings, err := m.db.GetSettings()
	if err != nil {
		return nil, err
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		return nil, err
	}

	taskID := uuid.New().String()
	cleanTitle := sanitizeFilename(title)
	if cleanTitle == "" {
		cleanTitle = "未命名影视"
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = cleanTitle
	}
	cleanEp := sanitizeFilename(episode)
	if cleanEp == "" {
		cleanEp = "正片"
	}

	cleanUser := sanitizeFilename(username)
	if cleanUser == "" {
		cleanUser = "default"
	}

	// User-isolated series directory: downloads/{user}/{cleanTitle}/
	seriesDir := filepath.Join(settings.DownloadDir, cleanUser, cleanTitle)
	_ = os.MkdirAll(seriesDir, 0755)

	ext := detectVideoExtension(sourceURL)
	filename := fmt.Sprintf("%s - %s%s", cleanTitle, cleanEp, ext)
	outPath := filepath.Join(seriesDir, filename)
	// If a non-empty file already exists with this exact name, generate a unique filename to avoid clobbering
	if fi, err := os.Stat(outPath); err == nil && fi.Size() > 0 {
		outPath = EnsureUniqueFilePath(outPath)
		filename = filepath.Base(outPath)
	}
	relPath := filepath.ToSlash(filepath.Join(cleanUser, cleanTitle, filename))
	tempDir := filepath.Join(settings.DownloadDir, ".temp", taskID)

	task := &model.DownloadTask{
		ID:           taskID,
		UserID:       userID,
		Username:     username,
		Title:        title,
		Episode:      episode,
		SourceName:   sourceName,
		SourceURL:    sourceURL,
		FilePath:     outPath,
		RelativePath: relPath,
		TempDir:      tempDir,
		Status:       model.StatusPending,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err := m.db.SaveTask(task); err != nil {
		return nil, err
	}

	m.TriggerSchedule()
	return task, nil
}

// CreateTasksBatch creates and queues multiple download tasks in an atomic SQLite transaction
func (m *Manager) CreateTasksBatch(title, sourceName, userID, username string, episodes []model.Episode, autoMerge ...bool) ([]*model.DownloadTask, error) {
	shouldMerge := len(autoMerge) > 0 && autoMerge[0]
	return m.CreateTasksBatchWithBatchID(title, sourceName, userID, username, episodes, shouldMerge, "")
}

// CreateTasksBatchWithBatchID creates and queues download tasks with optional shared AutoMergeBatchID
func (m *Manager) CreateTasksBatchWithBatchID(title, sourceName, userID, username string, episodes []model.Episode, autoMerge bool, customBatchID string) ([]*model.DownloadTask, error) {
	if len(episodes) == 0 {
		return nil, nil
	}

	settings, err := m.db.GetSettings()
	if err != nil {
		return nil, err
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		return nil, err
	}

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

	customBatchID = strings.TrimSpace(customBatchID)
	shouldAutoMerge := (autoMerge && len(episodes) >= 2) || (autoMerge && customBatchID != "")
	var batchID string
	if shouldAutoMerge {
		if customBatchID != "" {
			batchID = customBatchID
		} else {
			batchID = "amb_" + uuid.New().String()[:12]
		}
	}

	now := time.Now()
	var tasks []*model.DownloadTask
	var newTasks []*model.DownloadTask

	allocatedBatchPaths := make(map[string]bool)
	seenBatchEpisodes := make(map[string]*model.DownloadTask)

	for idx, ep := range episodes {
		cleanEpName := strings.TrimSpace(ep.Name)
		if cleanEpName == "" {
			cleanEpName = fmt.Sprintf("第%d集", idx+1)
		}

		// Deduplicate within the current batch: if the same episode was already added in this batch, reuse it
		if existingInBatch, ok := seenBatchEpisodes[cleanEpName]; ok {
			tasks = append(tasks, existingInBatch)
			continue
		}

		// Deduplicate: if an active task (pending, downloading, merging) already exists for this episode, reuse it
		if existing, _ := m.db.GetActiveTaskByUserTitleEpisode(userID, title, ep.Name); existing != nil {
			if batchID != "" && existing.AutoMergeBatchID != batchID {
				existing.AutoMergeBatchID = batchID
				_ = m.db.SaveTask(existing)
				m.mu.Lock()
				if at, running := m.activeTasks[existing.ID]; running && at.task != nil {
					at.mu.Lock()
					at.task.AutoMergeBatchID = batchID
					at.mu.Unlock()
				}
				m.mu.Unlock()
			}
			seenBatchEpisodes[cleanEpName] = existing
			tasks = append(tasks, existing)
			continue
		}

		taskID := uuid.New().String()
		cleanEp := sanitizeFilename(cleanEpName)
		if cleanEp == "" {
			cleanEp = fmt.Sprintf("第%d集", idx+1)
		}
		ext := detectVideoExtension(ep.URL)
		filename := fmt.Sprintf("%s - %s%s", cleanTitle, cleanEp, ext)
		outPath := filepath.Join(seriesDir, filename)
		if fi, err := os.Stat(outPath); (err == nil && fi.Size() > 0) || allocatedBatchPaths[outPath] {
			dir := filepath.Dir(outPath)
			ext := filepath.Ext(outPath)
			base := strings.TrimSuffix(filepath.Base(outPath), ext)
			counter := 1
			for {
				candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, counter, ext))
				cFi, cErr := os.Stat(candidate)
				if (os.IsNotExist(cErr) || (cErr == nil && cFi.Size() == 0)) && !allocatedBatchPaths[candidate] {
					outPath = candidate
					break
				}
				counter++
				if counter > 999 {
					outPath = candidate
					break
				}
			}
			filename = filepath.Base(outPath)
		}
		allocatedBatchPaths[outPath] = true
		relPath := filepath.ToSlash(filepath.Join(cleanUser, cleanTitle, filename))
		tempDir := filepath.Join(settings.DownloadDir, ".temp", taskID)

		taskCreatedAt := now.Add(time.Duration(idx) * time.Millisecond)
		t := &model.DownloadTask{
			ID:               taskID,
			UserID:           userID,
			Username:         username,
			Title:            title,
			Episode:          ep.Name,
			SourceName:       sourceName,
			SourceURL:        ep.URL,
			FilePath:         outPath,
			RelativePath:     relPath,
			TempDir:          tempDir,
			Status:           model.StatusPending,
			AutoMergeBatchID: batchID,
			CreatedAt:        taskCreatedAt,
			UpdatedAt:        taskCreatedAt,
		}
		seenBatchEpisodes[cleanEpName] = t
		tasks = append(tasks, t)
		newTasks = append(newTasks, t)
	}

	if len(newTasks) > 0 {
		if err := m.db.BatchSaveTasks(newTasks); err != nil {
			return nil, err
		}
		m.TriggerSchedule()
	}

	return tasks, nil
}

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
		if at.task != nil && at.task.Status == model.StatusMerging && at.task.UserID == userID && at.task.Title == title {
			existingTask := at.task
			m.mu.Unlock()
			log.Printf("[MergeEpisodes] Merge task for '%s' already in progress (task: %s), reusing existing task.", title, existingTask.ID)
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
		_ = m.db.DeleteTask(mergedTaskID)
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
		_ = m.db.SaveTask(task)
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
		log.Printf("[Merge] FFmpeg direct copy with bsf failed: %v, output: %s. Trying plain copy...", err, string(output))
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
			log.Printf("[Merge] FFmpeg plain copy failed: %v, output: %s. Trying audio remux...", err2, string(output2))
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
				log.Printf("[Merge] FFmpeg audio remux failed: %v, output: %s. Trying video/audio transcode fallback...", err3, string(output3))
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

	log.Printf("[Merge] 成功将 %d 集合并生成全集文件: %s (%d bytes)", task.TotalSegments, outputPath, finalBytes)
}

// scheduleNext checks if there are free task slots and starts pending tasks
func (m *Manager) scheduleNext() {
	if m.isClosing() {
		return
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		log.Printf("[Schedule] Disk space guard warning: %v (pausing task dispatch)", err)
		// Re-check later: the operator may free disk space without any task event.
		m.scheduleRetry(30 * time.Second)
		return
	}

	settings, err := m.db.GetSettings()
	maxConcurrent := 3
	if err == nil && settings.MaxConcurrentTasks > 0 {
		maxConcurrent = settings.MaxConcurrentTasks
	}

	m.mu.Lock()
	activeCount := len(m.activeTasks)
	if activeCount >= maxConcurrent {
		m.mu.Unlock()
		return
	}
	slots := maxConcurrent - activeCount
	m.mu.Unlock()

	tasks, err := m.db.GetPendingTasks(slots + 50)
	if err != nil {
		return
	}

	now := time.Now()
	started := 0
	var earliestCooldown time.Time
	for _, t := range tasks {
		m.mu.Lock()
		if len(m.activeTasks) >= maxConcurrent {
			m.mu.Unlock()
			break
		}
		// If task is waiting in retry backoff cooldown, skip it for now
		if until, waiting := m.retryWaitUntil[t.ID]; waiting {
			if now.Before(until) {
				if earliestCooldown.IsZero() || until.Before(earliestCooldown) {
					earliestCooldown = until
				}
				m.mu.Unlock()
				continue
			}
			delete(m.retryWaitUntil, t.ID)
		}
		_, running := m.activeTasks[t.ID]
		m.mu.Unlock()

		if !running {
			if err := m.StartTask(t.ID); err != nil {
				log.Printf("[Schedule] StartTask %s notice: %v", t.ID, err)
			} else {
				started++
			}
		}
	}

	// If nothing could be started only because candidates were in cooldown, wake up again
	// at the earliest expiry instead of waiting for an unrelated event.
	if started == 0 && !earliestCooldown.IsZero() {
		delay := time.Until(earliestCooldown)
		if delay < time.Second {
			delay = time.Second
		}
		m.scheduleRetry(delay)
	}
}

// scheduleRetry coalesces a delayed scheduler wake-up (disk guard or retry cooldown).
func (m *Manager) scheduleRetry(delay time.Duration) {
	if delay <= 0 {
		delay = time.Second
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	if m.retryTimer != nil {
		m.retryTimer.Stop()
	}
	m.retryTimer = time.AfterFunc(delay, m.TriggerSchedule)
}

// scheduleWorker listens on scheduleTrigger events and coalesces rapid concurrent scheduling requests
func (m *Manager) scheduleWorker() {
	for {
		select {
		case <-m.stopCh:
			return
		case <-m.scheduleTrigger:
			if m.isClosing() {
				return
			}
			m.scheduleNext()
		}
	}
}

// TriggerSchedule non-blockingly signals the background schedule worker to wake up and start queued tasks
func (m *Manager) TriggerSchedule() {
	if m.isClosing() {
		return
	}
	select {
	case m.scheduleTrigger <- struct{}{}:
	default:
	}
}

// StartTask starts executing a download task
func (m *Manager) StartTask(taskID string) error {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return fmt.Errorf("server is shutting down")
	}
	if _, running := m.activeTasks[taskID]; running {
		m.mu.Unlock()
		return fmt.Errorf("task already running")
	}

	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		m.mu.Unlock()
		return err
	}

	// Re-check the persisted status inside m.mu: scheduleNext picks candidates from a
	// snapshot, and PauseTask may have flipped this task to paused in between. Starting it
	// anyway would silently overwrite the user's pause with "downloading".
	if task.Status != model.StatusPending {
		m.mu.Unlock()
		return fmt.Errorf("任务状态已变为 %s，跳过本次启动", task.Status)
	}

	if task.SourceName == "本地合并" || task.SourceURL == "" {
		m.mu.Unlock()
		task.Status = model.StatusFailed
		task.ErrorMsg = "全集合并任务已中断，请在已完成分集中重新发起合并"
		task.SpeedBytesSec = 0
		_ = m.db.SaveTask(task)
		m.broadcast(model.DownloadEvent{
			TaskID:        task.ID,
			UserID:        task.UserID,
			Title:         task.Title,
			Episode:       task.Episode,
			Status:        model.StatusFailed,
			Progress:      task.Progress,
			ErrorMsg:      task.ErrorMsg,
			SpeedBytesSec: 0,
		})
		return fmt.Errorf("全集合并任务不可直接调度下载，请在分集中重新发起合并")
	}

	ctx, cancel := context.WithCancel(context.Background())
	at := &activeTask{
		task:   task,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	m.activeTasks[taskID] = at
	m.jobWG.Add(1)
	task.Status = model.StatusDownloading
	m.mu.Unlock()

	// Persist a snapshot taken under at.mu: Shutdown flips at.task.Status to paused while
	// this save is in flight, and reading the live pointer raced with that write.
	at.mu.Lock()
	initialSave := *at.task
	at.mu.Unlock()
	_ = m.db.SaveTask(&initialSave)

	// Check if this is a direct MP4/video link or an M3U8 stream
	if IsDirectVideoURL(task.SourceURL) {
		go func() {
			defer m.jobWG.Done()
			m.runDirectFileTask(ctx, at)
		}()
	} else {
		go func() {
			defer m.jobWG.Done()
			m.runM3U8Task(ctx, at)
		}()
	}

	return nil
}

func (m *Manager) runM3U8Task(ctx context.Context, at *activeTask) {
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

		m.mu.Lock()
		delete(m.activeTasks, task.ID)
		_, isDeleted := m.deletedTasks[task.ID]
		m.mu.Unlock()

		if isDeleted {
			m.TriggerSchedule()
			return
		}

		// Snapshot the task under the lock: the speed ticker and Pause/Retry handlers
		// read and mutate these fields concurrently, so every access must hold at.mu.
		at.mu.Lock()
		snapshot := *task
		at.mu.Unlock()
		if snapshot.Status != model.StatusDownloading {
			snapshot.SpeedBytesSec = 0
		}

		// Guard: If task was cancelled and deleted from database, do not re-insert or broadcast
		existing, _ := m.db.GetTaskByID(snapshot.ID)
		if existing == nil {
			m.TriggerSchedule()
			return
		}
		if existing.Status == model.StatusPending && (snapshot.Status == model.StatusPaused || snapshot.Status == model.StatusFailed) {
			m.TriggerSchedule()
			return
		}

		_ = m.db.SaveTask(&snapshot)

		m.broadcast(model.DownloadEvent{
			TaskID:             snapshot.ID,
			UserID:             snapshot.UserID,
			Title:              snapshot.Title,
			Episode:            snapshot.Episode,
			Status:             snapshot.Status,
			Progress:           snapshot.Progress,
			DownloadedSegments: snapshot.DownloadedSegments,
			TotalSegments:      snapshot.TotalSegments,
			TotalBytes:         snapshot.TotalBytes,
			ErrorMsg:           snapshot.ErrorMsg,
		})

		// Trigger next queued task
		m.TriggerSchedule()
	}()

	settings, err := m.db.GetSettings()
	if err != nil {
		settings = model.Settings{MaxThreadsPerTask: 8, EnableFFmpeg: true, FFmpegPath: "ffmpeg"}
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = err.Error()
		at.mu.Unlock()
		log.Printf("[Downloader] Disk space guard triggered for %s (%s): %v", task.Title, task.Episode, err)
		return
	}

	// 1. Parse M3U8
	log.Printf("[Downloader] Parsing M3U8: %s", task.SourceURL)
	playlist, err := ParseM3U8(ctx, m.httpClient, task.SourceURL)
	if err != nil {
		if ctx.Err() == context.Canceled {
			at.mu.Lock()
			task.Status = model.StatusPaused
			at.mu.Unlock()
			return
		}

		m.mu.Lock()
		retryCount := m.autoRetryCounts[task.ID]
		if isTransientNetworkError(err) && retryCount < 3 {
			m.autoRetryCounts[task.ID] = retryCount + 1
			m.retryWaitUntil[task.ID] = time.Now().Add(12 * time.Second)
			m.mu.Unlock()

			at.mu.Lock()
			task.Status = model.StatusPending
			task.ErrorMsg = fmt.Sprintf("网络暂时中断，将在 12 秒后自动重试 (%d/3): %v", retryCount+1, err)
			at.mu.Unlock()
			log.Printf("[Downloader] Transient M3U8 parse error for %s (%s), auto-retry (%d/3) in 12s", task.Title, task.Episode, retryCount+1)
			time.AfterFunc(12*time.Second, func() { m.TriggerSchedule() })
			return
		}
		delete(m.autoRetryCounts, task.ID)
		delete(m.retryWaitUntil, task.ID)
		m.mu.Unlock()

		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = fmt.Sprintf("M3U8 parse error: %v", err)
		at.mu.Unlock()
		return
	}

	at.mu.Lock()
	task.TotalSegments = len(playlist.Segments)
	parsedSnapshot := *task
	at.mu.Unlock()
	_ = m.db.SaveTask(&parsedSnapshot)

	// 2. Download TS segments
	pool := NewWorkerPool(settings.MaxThreadsPerTask, m.speedLimiter)
	at.mu.Lock()
	task.TotalBytes = 0
	at.mu.Unlock()
	err = pool.DownloadSegments(ctx, playlist, parsedSnapshot.TempDir, func(downloaded int, total int, newBytes int64, isNetworkTransfer bool) {
		at.mu.Lock()
		task.DownloadedSegments = downloaded
		task.TotalSegments = total
		if total > 0 {
			task.Progress = float64(downloaded) / float64(total) * 100.0
		}
		task.TotalBytes += newBytes
		at.mu.Unlock()

		if isNetworkTransfer {
			atomic.AddInt64(&at.recentBytes, newBytes)
		}
	})

	if err != nil {
		if ctx.Err() == context.Canceled {
			at.mu.Lock()
			task.Status = model.StatusPaused
			at.mu.Unlock()
			return
		}

		m.mu.Lock()
		retryCount := m.autoRetryCounts[task.ID]
		if isTransientNetworkError(err) && retryCount < 3 {
			m.autoRetryCounts[task.ID] = retryCount + 1
			m.retryWaitUntil[task.ID] = time.Now().Add(12 * time.Second)
			m.mu.Unlock()

			at.mu.Lock()
			task.Status = model.StatusPending
			task.ErrorMsg = fmt.Sprintf("网络分片传输受阻，将在 12 秒后断点续传重试 (%d/3): %v", retryCount+1, err)
			at.mu.Unlock()
			log.Printf("[Downloader] Transient segment error for %s (%s), auto-retry (%d/3) in 12s", task.Title, task.Episode, retryCount+1)
			time.AfterFunc(12*time.Second, func() { m.TriggerSchedule() })
			return
		}
		delete(m.autoRetryCounts, task.ID)
		delete(m.retryWaitUntil, task.ID)
		m.mu.Unlock()

		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = fmt.Sprintf("Download segments error: %v", err)
		at.mu.Unlock()
		return
	}

	// 3. Merging TS files into MP4 (guarded by mergeSem)
	at.mu.Lock()
	task.Status = model.StatusMerging
	task.SpeedBytesSec = 0
	mergingSnapshot := *task
	at.mu.Unlock()
	_ = m.db.SaveTask(&mergingSnapshot)

	m.broadcast(model.DownloadEvent{
		TaskID:   mergingSnapshot.ID,
		UserID:   mergingSnapshot.UserID,
		Title:    mergingSnapshot.Title,
		Episode:  mergingSnapshot.Episode,
		Status:   mergingSnapshot.Status,
		Progress: 100.0,
	})

	select {
	case m.mergeSem <- struct{}{}:
	case <-ctx.Done():
		at.mu.Lock()
		task.Status = model.StatusPaused
		at.mu.Unlock()
		return
	}
	merger := NewMerger(settings.EnableFFmpeg, settings.FFmpegPath)
	finalPath, err := func() (string, error) {
		defer func() { <-m.mergeSem }()
		return merger.MergeSegments(mergingSnapshot.TempDir, mergingSnapshot.FilePath, mergingSnapshot.TotalSegments, playlist.HasDiscontinuity)
	}()

	if err != nil {
		if ctx.Err() == context.Canceled {
			at.mu.Lock()
			task.Status = model.StatusPaused
			at.mu.Unlock()
			return
		}
		at.mu.Lock()
		task.Status = model.StatusFailed
		// The "merging" event reports 100% because every segment finished, but a failed
		// merge is not a finished task; leaving 100% makes the UI show a failed task at
		// full progress.
		task.Progress = 0
		task.ErrorMsg = fmt.Sprintf("Merge error: %v", err)
		at.mu.Unlock()
		return
	}

	at.mu.Lock()
	task.FilePath = finalPath
	if fi, statErr := os.Stat(finalPath); statErr == nil && fi.Size() > 0 {
		task.TotalBytes = fi.Size()
	}
	absBase, _ := filepath.Abs(settings.DownloadDir)
	if rel, err := filepath.Rel(absBase, finalPath); err == nil && !strings.HasPrefix(rel, "..") {
		task.RelativePath = filepath.ToSlash(rel)
	}
	task.Status = model.StatusCompleted
	task.Progress = 100.0
	task.ErrorMsg = ""
	completedSnapshot := *task
	at.mu.Unlock()

	m.mu.Lock()
	delete(m.autoRetryCounts, completedSnapshot.ID)
	delete(m.retryWaitUntil, completedSnapshot.ID)
	m.mu.Unlock()
	log.Printf("[Downloader] Task completed: %s - %s (file: %s)", completedSnapshot.Title, completedSnapshot.Episode, finalPath)

	// Persist completed status immediately to database before triggering auto-merge
	// so concurrent ClaimAutoMergeBatch sees all completed episodes without race condition
	_ = m.db.SaveTask(&completedSnapshot)

	if completedSnapshot.AutoMergeBatchID != "" {
		go m.checkAndTriggerAutoMerge(completedSnapshot.AutoMergeBatchID, completedSnapshot.UserID, completedSnapshot.Username, completedSnapshot.Title)
	}
}

// runDirectFileTask downloads standalone files (.mp4 / .mkv / .webm) with resume support
func (m *Manager) runDirectFileTask(ctx context.Context, at *activeTask) {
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

		m.mu.Lock()
		delete(m.activeTasks, task.ID)
		_, isDeleted := m.deletedTasks[task.ID]
		m.mu.Unlock()

		if isDeleted {
			m.TriggerSchedule()
			return
		}

		// Snapshot the task under the lock: the speed ticker and Pause/Retry handlers
		// read and mutate these fields concurrently, so every access must hold at.mu.
		at.mu.Lock()
		snapshot := *task
		at.mu.Unlock()
		if snapshot.Status != model.StatusDownloading {
			snapshot.SpeedBytesSec = 0
		}

		// Guard: If task was cancelled and deleted from database, do not re-insert or broadcast
		existing, _ := m.db.GetTaskByID(snapshot.ID)
		if existing == nil {
			m.TriggerSchedule()
			return
		}
		if existing.Status == model.StatusPending && (snapshot.Status == model.StatusPaused || snapshot.Status == model.StatusFailed) {
			m.TriggerSchedule()
			return
		}

		_ = m.db.SaveTask(&snapshot)

		m.broadcast(model.DownloadEvent{
			TaskID:             snapshot.ID,
			UserID:             snapshot.UserID,
			Title:              snapshot.Title,
			Episode:            snapshot.Episode,
			Status:             snapshot.Status,
			Progress:           snapshot.Progress,
			DownloadedSegments: snapshot.DownloadedSegments,
			TotalSegments:      snapshot.TotalSegments,
			TotalBytes:         snapshot.TotalBytes,
			ErrorMsg:           snapshot.ErrorMsg,
		})

		m.TriggerSchedule()
	}()

	settings, err := m.db.GetSettings()
	if err != nil {
		settings = model.Settings{MaxThreadsPerTask: 8}
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = err.Error()
		at.mu.Unlock()
		return
	}

	at.mu.Lock()
	task.TotalSegments = 1
	at.mu.Unlock()
	pool := NewWorkerPool(settings.MaxThreadsPerTask, m.speedLimiter)

	err = pool.DownloadDirectFile(ctx, task.SourceURL, task.FilePath, func(downloadedBytes int64, totalBytes int64, newBytes int64) {
		at.mu.Lock()
		task.TotalBytes = totalBytes
		if totalBytes > 0 {
			task.Progress = float64(downloadedBytes) / float64(totalBytes) * 100.0
		}
		if downloadedBytes >= totalBytes && totalBytes > 0 {
			task.DownloadedSegments = 1
		}
		at.mu.Unlock()

		if newBytes > 0 {
			atomic.AddInt64(&at.recentBytes, newBytes)
		}
	})

	if err != nil {
		if ctx.Err() == context.Canceled {
			at.mu.Lock()
			task.Status = model.StatusPaused
			at.mu.Unlock()
			return
		}

		m.mu.Lock()
		retryCount := m.autoRetryCounts[task.ID]
		if isTransientNetworkError(err) && retryCount < 3 {
			m.autoRetryCounts[task.ID] = retryCount + 1
			m.retryWaitUntil[task.ID] = time.Now().Add(12 * time.Second)
			m.mu.Unlock()

			at.mu.Lock()
			task.Status = model.StatusPending
			task.ErrorMsg = fmt.Sprintf("直接下载暂时中断，将在 12 秒后断点续传重试 (%d/3): %v", retryCount+1, err)
			at.mu.Unlock()
			log.Printf("[Downloader] Transient error for direct file task %s, auto-retry (%d/3) in 12s", task.ID, retryCount+1)
			time.AfterFunc(12*time.Second, func() { m.TriggerSchedule() })
			return
		}
		delete(m.autoRetryCounts, task.ID)
		delete(m.retryWaitUntil, task.ID)
		m.mu.Unlock()

		at.mu.Lock()
		task.Status = model.StatusFailed
		task.ErrorMsg = err.Error()
		at.mu.Unlock()
		return
	}

	at.mu.Lock()
	task.Status = model.StatusCompleted
	task.Progress = 100.0
	task.DownloadedSegments = 1
	task.SpeedBytesSec = 0
	if fi, err := os.Stat(task.FilePath); err == nil && fi.Size() > 0 {
		task.TotalBytes = fi.Size()
	}
	absBase, _ := filepath.Abs(settings.DownloadDir)
	if rel, err := filepath.Rel(absBase, task.FilePath); err == nil && !strings.HasPrefix(rel, "..") {
		task.RelativePath = filepath.ToSlash(rel)
	}
	completedSnapshot := *task
	at.mu.Unlock()

	m.mu.Lock()
	delete(m.autoRetryCounts, completedSnapshot.ID)
	delete(m.retryWaitUntil, completedSnapshot.ID)
	m.mu.Unlock()
	log.Printf("[Downloader] Direct file download completed: %s (size: %d bytes)", completedSnapshot.FilePath, completedSnapshot.TotalBytes)

	// Persist completed status immediately to database before triggering auto-merge
	// so concurrent ClaimAutoMergeBatch sees all completed episodes without race condition
	_ = m.db.SaveTask(&completedSnapshot)

	if completedSnapshot.AutoMergeBatchID != "" {
		go m.checkAndTriggerAutoMerge(completedSnapshot.AutoMergeBatchID, completedSnapshot.UserID, completedSnapshot.Username, completedSnapshot.Title)
	}
}

// checkAndTriggerAutoMerge verifies if all tasks of a batch are completed and automatically triggers episode merging on the server
func (m *Manager) checkAndTriggerAutoMerge(batchID, userID, username, title string) {
	if batchID == "" || m.isClosing() {
		return
	}
	taskIDs, claimed, err := m.db.ClaimAutoMergeBatch(batchID, userID)
	if err != nil {
		log.Printf("[AutoMerge] Failed to claim batch '%s': %v", batchID, err)
		return
	}
	if !claimed || len(taskIDs) < 2 {
		return
	}

	log.Printf("[AutoMerge] All %d episodes for batch '%s' (%s) completed! Triggering autonomous server-side merge...", len(taskIDs), batchID, title)
	_, mergeErr := m.MergeEpisodes(title, taskIDs, "", userID, username)
	if mergeErr != nil {
		log.Printf("[AutoMerge] Auto merge failed for %s: %v", title, mergeErr)
		// ClaimAutoMergeBatch clears the batch IDs to prevent duplicate merges. If the
		// merge itself fails, restore them so a later completion/refresh can retry.
		if restoreErr := m.db.RestoreAutoMergeBatchID(batchID, taskIDs); restoreErr != nil {
			log.Printf("[AutoMerge] Failed to restore batch '%s': %v", batchID, restoreErr)
			return
		}

		m.mu.Lock()
		m.autoMergeRetries[batchID]++
		attempt := m.autoMergeRetries[batchID]
		if attempt > 3 {
			delete(m.autoMergeRetries, batchID)
		}
		m.mu.Unlock()
		if attempt <= 3 && !m.isClosing() {
			time.AfterFunc(time.Duration(attempt)*45*time.Second, func() {
				m.checkAndTriggerAutoMerge(batchID, userID, username, title)
			})
		}
		return
	}

	m.mu.Lock()
	delete(m.autoMergeRetries, batchID)
	m.mu.Unlock()
}

// PauseTask pauses a running task
func (m *Manager) PauseTask(taskID string) error {
	m.mu.Lock()
	delete(m.retryWaitUntil, taskID)
	at, running := m.activeTasks[taskID]
	if !running {
		m.mu.Unlock()
		task, err := m.db.GetTaskByID(taskID)
		if err != nil {
			return err
		}
		if task.SourceName == "本地合并" || task.SourceURL == "" {
			return fmt.Errorf("全集合并任务不支持暂停，如需停止请直接删除该合并任务")
		}
		switch task.Status {
		case model.StatusPaused:
			// Already paused: idempotent success, nothing to persist or broadcast.
			return nil
		case model.StatusDownloading, model.StatusPending, model.StatusMerging:
			task.Status = model.StatusPaused
			_ = m.db.SaveTask(task)
			m.broadcast(model.DownloadEvent{
				TaskID:             task.ID,
				UserID:             task.UserID,
				Title:              task.Title,
				Episode:            task.Episode,
				Status:             model.StatusPaused,
				Progress:           task.Progress,
				SpeedBytesSec:      0,
				DownloadedSegments: task.DownloadedSegments,
				TotalSegments:      task.TotalSegments,
				TotalBytes:         task.TotalBytes,
				ErrorMsg:           "",
			})
			return nil
		case model.StatusCompleted:
			// Returning nil here made the UI toast "任务已暂停" and inflated BatchPause's
			// count for tasks that were never paused.
			return fmt.Errorf("任务已完成，无法暂停")
		case model.StatusFailed:
			return fmt.Errorf("任务已失败，如需重新下载请使用重试")
		default:
			return fmt.Errorf("任务当前状态为 %s，无法暂停", task.Status)
		}
	}

	at.mu.Lock()
	if at.task != nil && (at.task.SourceName == "本地合并" || at.task.SourceURL == "") {
		at.mu.Unlock()
		m.mu.Unlock()
		return fmt.Errorf("全集合并任务不支持暂停，如需停止请直接删除该合并任务")
	}
	if at.task != nil {
		at.task.Status = model.StatusPaused
	}
	at.mu.Unlock()
	at.cancel()
	m.mu.Unlock()
	return nil
}

// RetryTask resets a failed or paused task to pending and re-queues it for download
func (m *Manager) RetryTask(taskID string) error {
	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		return err
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return fmt.Errorf("全集合并任务不能作为网络下载重试，请在已完成分集中重新发起合并")
	}

	// 1. Cancel and remove active running task if still hanging or active
	m.mu.Lock()
	at, running := m.activeTasks[taskID]
	if running {
		at.cancel()
		delete(m.activeTasks, taskID)
	}
	// Reset auto-retry counter and backoff timer so manual retries receive fresh tolerance
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()

	if running && at != nil && at.done != nil {
		select {
		case <-at.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	task.Status = model.StatusPending
	task.ErrorMsg = ""
	task.SpeedBytesSec = 0
	_ = m.db.SaveTask(task)

	// Broadcast reset event so frontend immediately updates badge/status
	m.broadcast(model.DownloadEvent{
		TaskID:             task.ID,
		UserID:             task.UserID,
		Title:              task.Title,
		Episode:            task.Episode,
		Status:             model.StatusPending,
		Progress:           task.Progress,
		SpeedBytesSec:      0,
		DownloadedSegments: task.DownloadedSegments,
		TotalSegments:      task.TotalSegments,
		TotalBytes:         task.TotalBytes,
		ErrorMsg:           "",
	})

	m.TriggerSchedule()
	return nil
}

// ResumeTask resumes a paused or failed task
func (m *Manager) ResumeTask(taskID string) error {
	task, err := m.db.GetTaskByID(taskID)
	if err != nil {
		return err
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return fmt.Errorf("全集合并任务不能作为网络下载恢复，请在已完成分集中重新发起合并")
	}
	return m.RetryTask(taskID)
}

// SwitchTaskSource cleanly switches an existing task to a new source URL and restarts it in-place,
// preserving the task ID, file paths, and crucially the AutoMergeBatchID so full-series auto merge
// does not lose this episode.
func (m *Manager) SwitchTaskSource(taskID string, newSourceName string, newSourceURL string) (*model.DownloadTask, error) {
	newSourceName = strings.TrimSpace(newSourceName)
	newSourceURL = strings.TrimSpace(newSourceURL)
	if newSourceName == "" || newSourceURL == "" {
		return nil, fmt.Errorf("采集源名称与播放地址不能为空")
	}

	task, err := m.db.GetTaskByID(taskID)
	if err != nil || task == nil {
		return nil, fmt.Errorf("找不到下载任务: %s", taskID)
	}
	if task.SourceName == "本地合并" || task.SourceURL == "" {
		return nil, fmt.Errorf("全集合并任务不支持换源重试")
	}

	// 1. Cancel and unregister running active task worker
	m.mu.Lock()
	at, running := m.activeTasks[taskID]
	if running {
		at.cancel()
		delete(m.activeTasks, taskID)
	}
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()

	if running && at != nil && at.done != nil {
		select {
		case <-at.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	// 2. Clean up temporary directory and partial file from previous source to prevent segment mixing
	if task.TempDir != "" {
		_ = os.RemoveAll(task.TempDir)
	}
	settings, _ := m.db.GetSettings()
	if settings.DownloadDir != "" {
		standardTemp := filepath.Join(settings.DownloadDir, ".temp", taskID)
		_ = os.RemoveAll(standardTemp)
	}
	if task.FilePath != "" {
		_ = os.Remove(task.FilePath + ".part")
	}

	// 3. Update task metadata in-place while keeping taskID and AutoMergeBatchID intact
	task.SourceName = newSourceName
	task.SourceURL = newSourceURL

	newExt := detectVideoExtension(newSourceURL)
	if task.FilePath != "" {
		oldExt := filepath.Ext(task.FilePath)
		if oldExt != "" && !strings.EqualFold(oldExt, newExt) {
			task.FilePath = strings.TrimSuffix(task.FilePath, oldExt) + newExt
		}
	}
	if task.RelativePath != "" {
		oldExt := filepath.Ext(task.RelativePath)
		if oldExt != "" && !strings.EqualFold(oldExt, newExt) {
			task.RelativePath = strings.TrimSuffix(task.RelativePath, oldExt) + newExt
		}
	}
	task.Status = model.StatusPending
	task.Progress = 0.0
	task.DownloadedSegments = 0
	task.TotalSegments = 0
	task.TotalBytes = 0
	task.SpeedBytesSec = 0
	task.ErrorMsg = ""
	task.UpdatedAt = time.Now()

	if err := m.db.SaveTask(task); err != nil {
		return nil, fmt.Errorf("更新任务信息失败: %w", err)
	}

	// 4. Broadcast reset event
	m.broadcast(model.DownloadEvent{
		TaskID:             task.ID,
		UserID:             task.UserID,
		Title:              task.Title,
		Episode:            task.Episode,
		Status:             model.StatusPending,
		Progress:           0.0,
		SpeedBytesSec:      0,
		DownloadedSegments: 0,
		TotalSegments:      0,
		TotalBytes:         0,
		ErrorMsg:           "",
	})

	m.TriggerSchedule()
	return task, nil
}

// DeleteTask cancels and deletes a task, and thoroughly cleans up all temporary segments
func (m *Manager) DeleteTask(taskID string, deleteFile bool) error {
	m.mu.Lock()
	m.deletedTasks[taskID] = struct{}{}
	at, running := m.activeTasks[taskID]
	if running {
		at.cancel()
		delete(m.activeTasks, taskID)
	}
	delete(m.autoRetryCounts, taskID)
	delete(m.retryWaitUntil, taskID)
	m.mu.Unlock()

	if running && at != nil && at.done != nil {
		select {
		case <-at.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	defer func() {
		m.mu.Lock()
		delete(m.deletedTasks, taskID)
		m.mu.Unlock()
	}()

	task, err := m.db.GetTaskByID(taskID)
	if err == nil {
		if task.AutoMergeBatchID != "" {
			m.mu.Lock()
			delete(m.autoMergeRetries, task.AutoMergeBatchID)
			m.mu.Unlock()
		}
		settings, _ := m.db.GetSettings()
		// Clean up temporary segments directory
		if task.TempDir != "" {
			_ = os.RemoveAll(task.TempDir)
		}
		if settings.DownloadDir != "" {
			standardTemp := filepath.Join(settings.DownloadDir, ".temp", taskID)
			_ = os.RemoveAll(standardTemp)
		}
		if deleteFile {
			targetPath := task.FilePath
			if targetPath == "" && task.RelativePath != "" && settings.DownloadDir != "" {
				targetPath = filepath.Join(settings.DownloadDir, task.RelativePath)
			} else if targetPath != "" && !filepath.IsAbs(targetPath) && settings.DownloadDir != "" {
				targetPath = filepath.Join(settings.DownloadDir, targetPath)
			}
			if targetPath != "" {
				_ = os.Remove(targetPath)
				_ = os.Remove(targetPath + ".part")
				baseWithoutExt := strings.TrimSuffix(targetPath, filepath.Ext(targetPath))
				for _, ext := range []string{".ts", ".mp4", ".mkv", ".webm", ".mov", ".flv", ".avi", ".m4v"} {
					_ = os.Remove(baseWithoutExt + ext)
					_ = os.Remove(baseWithoutExt + ext + ".part")
				}

				// Prune empty parent series directory if no other files remain
				parentDir := filepath.Dir(targetPath)
				if entries, err := os.ReadDir(parentDir); err == nil && len(entries) == 0 {
					_ = os.Remove(parentDir)

					// Prune empty user root directory if no other series remain
					userDir := filepath.Dir(parentDir)
					downloadDirAbs, _ := filepath.Abs(settings.DownloadDir)
					userDirAbs, _ := filepath.Abs(userDir)
					if userDirAbs != "" && userDirAbs != downloadDirAbs {
						if uEntries, err := os.ReadDir(userDir); err == nil && len(uEntries) == 0 {
							_ = os.Remove(userDir)
						}
					}
				}
			}
		}
	}

	err = m.db.DeleteTask(taskID)
	m.TriggerSchedule()
	return err
}

// TopTask boosts task priority to highest, reactivates paused/failed tasks to pending, and immediately wakes scheduler
func (m *Manager) TopTask(taskID string) error {
	maxPri, _ := m.db.GetMaxTaskPriority()
	if err := m.db.SetTaskPriority(taskID, maxPri+10); err != nil {
		return err
	}

	// Reset cooldown timer and retry count so user top takes effect immediately
	m.mu.Lock()
	delete(m.retryWaitUntil, taskID)
	delete(m.autoRetryCounts, taskID)
	m.mu.Unlock()

	task, err := m.db.GetTaskByID(taskID)
	if err == nil && (task.Status == model.StatusPaused || task.Status == model.StatusFailed) {
		if task.SourceName != "本地合并" && task.SourceURL != "" {
			task.Status = model.StatusPending
			task.ErrorMsg = ""
			task.SpeedBytesSec = 0
			_ = m.db.SaveTask(task)

			m.broadcast(model.DownloadEvent{
				TaskID:             task.ID,
				UserID:             task.UserID,
				Title:              task.Title,
				Episode:            task.Episode,
				Status:             model.StatusPending,
				Progress:           task.Progress,
				SpeedBytesSec:      0,
				DownloadedSegments: task.DownloadedSegments,
				TotalSegments:      task.TotalSegments,
				TotalBytes:         task.TotalBytes,
				ErrorMsg:           "",
			})
			m.TriggerSchedule()
		}
	} else if err == nil && task.Status == model.StatusPending {
		m.TriggerSchedule()
	}
	return nil
}

// BatchPause pauses multiple tasks
func (m *Manager) BatchPause(taskIDs []string) int {
	count := 0
	for _, id := range taskIDs {
		if err := m.PauseTask(id); err == nil {
			count++
		}
	}
	return count
}

// BatchResume resumes multiple tasks
func (m *Manager) BatchResume(taskIDs []string) int {
	count := 0
	for _, id := range taskIDs {
		if err := m.ResumeTask(id); err == nil {
			count++
		}
	}
	return count
}

// BatchDelete cancels and deletes multiple tasks in a single database transaction with aggregated file cleanup
func (m *Manager) BatchDelete(taskIDs []string, deleteFile bool) int {
	if len(taskIDs) == 0 {
		return 0
	}

	// 1. Cancel active running tasks and clear retries under manager lock
	m.mu.Lock()
	cancelled := make([]*activeTask, 0, len(taskIDs))
	for _, id := range taskIDs {
		m.deletedTasks[id] = struct{}{}
		if at, running := m.activeTasks[id]; running {
			at.cancel()
			delete(m.activeTasks, id)
			cancelled = append(cancelled, at)
		}
		delete(m.autoRetryCounts, id)
		delete(m.retryWaitUntil, id)
	}
	m.mu.Unlock()

	// 1b. Wait for cancelled workers to unwind before touching the filesystem.
	// Background workers (segment pool / ffmpeg merge) may still hold handles on the
	// temp dir and output file, which makes os.Remove fail on Windows and lets a
	// finishing worker recreate .part files right after the cleanup below.
	for _, at := range cancelled {
		if at == nil || at.done == nil {
			continue
		}
		select {
		case <-at.done:
		case <-time.After(2 * time.Second):
			log.Printf("[Downloader] BatchDelete: worker still running after 2s, continuing with cleanup")
		}
	}

	defer func() {
		m.mu.Lock()
		for _, id := range taskIDs {
			delete(m.deletedTasks, id)
		}
		m.mu.Unlock()
	}()

	// 2. Collect tasks, clean up temp directories and media files
	settings, _ := m.db.GetSettings()
	parentDirs := make(map[string]struct{})
	for _, id := range taskIDs {
		task, err := m.db.GetTaskByID(id)
		if err != nil || task == nil {
			continue
		}

		if task.AutoMergeBatchID != "" {
			m.mu.Lock()
			delete(m.autoMergeRetries, task.AutoMergeBatchID)
			m.mu.Unlock()
		}

		if task.TempDir != "" {
			_ = os.RemoveAll(task.TempDir)
		}
		if settings.DownloadDir != "" {
			standardTemp := filepath.Join(settings.DownloadDir, ".temp", id)
			_ = os.RemoveAll(standardTemp)
		}

		if deleteFile {
			targetPath := task.FilePath
			if targetPath == "" && task.RelativePath != "" && settings.DownloadDir != "" {
				targetPath = filepath.Join(settings.DownloadDir, task.RelativePath)
			} else if targetPath != "" && !filepath.IsAbs(targetPath) && settings.DownloadDir != "" {
				targetPath = filepath.Join(settings.DownloadDir, targetPath)
			}
			if targetPath != "" {
				_ = os.Remove(targetPath)
				_ = os.Remove(targetPath + ".part")
				baseWithoutExt := strings.TrimSuffix(targetPath, filepath.Ext(targetPath))
				for _, ext := range []string{".ts", ".mp4", ".mkv", ".webm", ".mov", ".flv", ".avi", ".m4v"} {
					_ = os.Remove(baseWithoutExt + ext)
					_ = os.Remove(baseWithoutExt + ext + ".part")
				}

				parentDir := filepath.Dir(targetPath)
				if parentDir != "" {
					parentDirs[parentDir] = struct{}{}
				}
			}
		}
	}

	// 3. Prune empty parent series directories and user folders
	if deleteFile && len(parentDirs) > 0 {
		downloadDirAbs, _ := filepath.Abs(settings.DownloadDir)

		for pDir := range parentDirs {
			if entries, err := os.ReadDir(pDir); err == nil && len(entries) == 0 {
				_ = os.Remove(pDir)

				userDir := filepath.Dir(pDir)
				userDirAbs, _ := filepath.Abs(userDir)
				if userDirAbs != "" && userDirAbs != downloadDirAbs {
					if uEntries, err := os.ReadDir(userDir); err == nil && len(uEntries) == 0 {
						_ = os.Remove(userDir)
					}
				}
			}
		}
	}

	// 4. Batch delete records from database in a single atomic transaction
	affected, err := m.db.BatchDeleteTasks(taskIDs)
	if err != nil {
		log.Printf("[Downloader] BatchDeleteTasks error: %v", err)
	}

	// 5. Wake scheduler once
	m.TriggerSchedule()

	return int(affected)
}

// CleanupUserTasks cancels all running tasks of a user and removes them from memory & scheduler
func (m *Manager) CleanupUserTasks(userID string, deleteFiles bool) error {
	tasks, err := m.db.GetTasksByUser(userID)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		_ = m.DeleteTask(t.ID, deleteFiles)
	}
	return nil
}

// Shutdown pauses all tasks cleanly
func (m *Manager) Shutdown() {
	m.stopOnce.Do(func() { close(m.stopCh) })

	m.mu.Lock()
	m.closing = true
	if m.retryTimer != nil {
		m.retryTimer.Stop()
		m.retryTimer = nil
	}
	var tasksToSave []*model.DownloadTask
	for _, at := range m.activeTasks {
		at.mu.Lock()
		if at.task != nil && (at.task.SourceName == "本地合并" || at.task.SourceURL == "" || at.task.Status == model.StatusMerging) {
			at.task.Status = model.StatusFailed
			at.task.ErrorMsg = "服务关闭导致合并中断，请重新发起合并"
			at.task.SpeedBytesSec = 0
		} else if at.task != nil {
			at.task.Status = model.StatusPaused
		}
		at.mu.Unlock()
		at.cancel()
		tasksToSave = append(tasksToSave, at.task)
	}
	m.mu.Unlock()

	// Wait for task/merge goroutines to finish before the caller closes the database.
	jobsDone := make(chan struct{})
	go func() {
		m.jobWG.Wait()
		close(jobsDone)
	}()
	select {
	case <-jobsDone:
	case <-time.After(15 * time.Second):
		log.Printf("[Downloader] Shutdown timed out waiting for %d active task(s) to stop", len(tasksToSave))
	}

	// Stop the ticker/scheduler/temp-cleaner before the DB is closed.
	bgDone := make(chan struct{})
	go func() {
		m.bgWG.Wait()
		close(bgDone)
	}()
	select {
	case <-bgDone:
	case <-time.After(5 * time.Second):
		log.Printf("[Downloader] Shutdown timed out waiting for background workers")
	}

	for _, t := range tasksToSave {
		_ = m.db.SaveTask(t)
	}
}

// SanitizeFilename cleanses and sanitizes strings destined for file or directory names.
// It removes illegal path characters, Windows control characters and reserved device names (CON, PRN, AUX, NUL, COM1-9, LPT1-9),
// strips trailing periods and spaces, falls back to a safe default if empty, and truncates overly long names.
func SanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unnamed"
	}

	// 1. Filter out control characters (< 32) and OS illegal characters: / \ : * ? " < > |
	var b strings.Builder
	for _, r := range s {
		if r < 32 || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			b.WriteRune('_')
		} else {
			b.WriteRune(r)
		}
	}
	s = b.String()

	// 2. Trim trailing dots and spaces (Windows restriction causes inaccessible files/folders)
	s = strings.TrimRight(s, ". ")
	if s == "" {
		s = "unnamed"
	}

	// 3. Guard against Windows reserved device names (CON, PRN, AUX, NUL, COM1-9, LPT1-9)
	baseName := s
	ext := ""
	if idx := strings.LastIndex(s, "."); idx != -1 {
		baseName = s[:idx]
		ext = s[idx:]
	}
	upperBase := strings.ToUpper(baseName)
	switch upperBase {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		s = "_" + baseName + ext
	}

	// 4. Enforce reasonable max length limit (200 runes) to prevent MAX_PATH filesystem failures
	runes := []rune(s)
	if len(runes) > 200 {
		if ext != "" {
			extRunes := []rune(ext)
			if len(extRunes) < 20 {
				s = string(runes[:200-len(extRunes)]) + ext
			} else {
				s = string(runes[:200])
			}
		} else {
			s = string(runes[:200])
		}
	}

	return strings.TrimSpace(s)
}

// detectVideoExtension determines the output file extension based on the source media URL.
// For direct video containers (.mkv, .webm, .mov, .flv, .avi, .m4v), it preserves their native extension.
// For HLS m3u8 playlists or standard MP4 streams, it defaults to ".mp4".
func detectVideoExtension(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		path := strings.ToLower(u.Path)
		for _, ext := range []string{".mkv", ".webm", ".mov", ".flv", ".avi", ".m4v", ".mp4"} {
			if strings.HasSuffix(path, ext) {
				return ext
			}
		}
	}
	return ".mp4"
}

func sanitizeFilename(s string) string {
	return SanitizeFilename(s)
}

// EnsureUniqueFilePath checks if targetPath exists on disk. If so, it appends an incrementing counter
// like "filename (1).mp4", "filename (2).mp4" before returning, guaranteeing that existing files are never overwritten.
func EnsureUniqueFilePath(targetPath string) string {
	if _, err := os.Stat(targetPath); os.IsNotExist(err) {
		return targetPath
	}

	dir := filepath.Dir(targetPath)
	ext := filepath.Ext(targetPath)
	base := strings.TrimSuffix(filepath.Base(targetPath), ext)

	counter := 1
	for {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, counter, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
		counter++
		if counter > 999 {
			break
		}
	}
	return targetPath
}

// CheckDiskSpaceGuard checks if available disk space meets the safety threshold
func (m *Manager) CheckDiskSpaceGuard() error {
	settings, err := m.db.GetSettings()
	if err != nil {
		return nil
	}

	info, err := GetDiskSpace(settings.DownloadDir)
	if err != nil {
		return nil
	}

	minGB := settings.MinFreeDiskGB
	if minGB <= 0 {
		minGB = 1
	}
	minRequired := uint64(minGB) * 1024 * 1024 * 1024

	if info.AvailableBytes < minRequired {
		return fmt.Errorf("磁盘可用空间不足（当前剩余 %s，低于安全防护阈值 %d GB），已阻止创建或合并任务以防系统磁盘写满", info.AvailableFormat, minGB)
	}
	return nil
}

type TempStats struct {
	TotalBytes      int64  `json:"totalBytes"`
	TotalFormat     string `json:"totalFormat"`
	TotalFolders    int    `json:"totalFolders"`
	OrphanedFolders int    `json:"orphanedFolders"`
	OrphanedBytes   int64  `json:"orphanedBytes"`
	OrphanedFormat  string `json:"orphanedFormat"`
}

// GetTempStats calculates total and orphaned disk usage inside .temp
func (m *Manager) GetTempStats() (*TempStats, error) {
	settings, err := m.db.GetSettings()
	if err != nil {
		return nil, err
	}

	tempBase := filepath.Join(settings.DownloadDir, ".temp")
	entries, err := os.ReadDir(tempBase)
	if err != nil {
		if os.IsNotExist(err) {
			return &TempStats{TotalFormat: "0 B", OrphanedFormat: "0 B"}, nil
		}
		return nil, err
	}

	stats := &TempStats{}
	m.mu.RLock()
	activeMap := make(map[string]bool)
	activeTempDirs := make(map[string]bool)
	hasMergingTask := false
	for id, at := range m.activeTasks {
		activeMap[id] = true
		// Workers write at.task.Status under at.mu (start/merge/finish), so take the same
		// lock for this snapshot instead of racing with those writes. Lock order stays
		// m.mu -> at.mu, matching speedTicker/PauseTask/Shutdown.
		at.mu.Lock()
		if at.task != nil {
			if at.task.Status == model.StatusMerging {
				hasMergingTask = true
			}
			if at.task.TempDir != "" {
				activeTempDirs[filepath.Base(at.task.TempDir)] = true
			}
		}
		at.mu.Unlock()
	}
	m.mu.RUnlock()

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		stats.TotalFolders++
		folderPath := filepath.Join(tempBase, entry.Name())
		var folderSize int64
		_ = filepath.Walk(folderPath, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && fi != nil && !fi.IsDir() {
				folderSize += fi.Size()
			}
			return nil
		})
		stats.TotalBytes += folderSize

		// Determine if orphaned (protecting active tasks and active merge jobs)
		isOrphan := false
		if !activeMap[entry.Name()] && !activeTempDirs[entry.Name()] {
			if strings.HasPrefix(entry.Name(), "merge_") {
				if !hasMergingTask {
					if fi, err := os.Stat(folderPath); err == nil && time.Since(fi.ModTime()) > 2*time.Hour {
						isOrphan = true
					}
				}
			} else {
				t, err := m.db.GetTaskByID(entry.Name())
				if err != nil || t == nil || t.Status == model.StatusCompleted {
					isOrphan = true
				}
			}
		}
		if isOrphan {
			stats.OrphanedFolders++
			stats.OrphanedBytes += folderSize
		}
	}

	stats.TotalFormat = formatDiskBytes(uint64(stats.TotalBytes))
	stats.OrphanedFormat = formatDiskBytes(uint64(stats.OrphanedBytes))
	return stats, nil
}

// CleanTempDirs removes orphaned or non-active temporary segment folders
func (m *Manager) CleanTempDirs(cleanAllNonActive bool) (int, int64, string, error) {
	settings, err := m.db.GetSettings()
	if err != nil {
		return 0, 0, "0 B", err
	}

	tempBase := filepath.Join(settings.DownloadDir, ".temp")
	entries, err := os.ReadDir(tempBase)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, "0 B", nil
		}
		return 0, 0, "0 B", err
	}

	m.mu.RLock()
	activeMap := make(map[string]bool)
	activeTempDirs := make(map[string]bool)
	hasMergingTask := false
	for id, at := range m.activeTasks {
		activeMap[id] = true
		// Workers write at.task.Status under at.mu (start/merge/finish), so take the same
		// lock for this snapshot instead of racing with those writes. Lock order stays
		// m.mu -> at.mu, matching speedTicker/PauseTask/Shutdown.
		at.mu.Lock()
		if at.task != nil {
			if at.task.Status == model.StatusMerging {
				hasMergingTask = true
			}
			if at.task.TempDir != "" {
				activeTempDirs[filepath.Base(at.task.TempDir)] = true
			}
		}
		at.mu.Unlock()
	}
	m.mu.RUnlock()

	cleanedCount := 0
	var freedBytes int64

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		folderName := entry.Name()
		if activeMap[folderName] || activeTempDirs[folderName] {
			continue
		}

		// Protect actively running merge temporary folders from accidental cleanup
		if strings.HasPrefix(folderName, "merge_") && (hasMergingTask || activeTempDirs[folderName]) {
			continue
		}

		shouldDelete := cleanAllNonActive
		if !shouldDelete {
			if strings.HasPrefix(folderName, "merge_") {
				folderPath := filepath.Join(tempBase, folderName)
				if fi, err := os.Stat(folderPath); err == nil && time.Since(fi.ModTime()) > 2*time.Hour {
					shouldDelete = true
				}
			} else {
				t, err := m.db.GetTaskByID(folderName)
				if err != nil || t == nil || t.Status == model.StatusCompleted {
					shouldDelete = true
				}
			}
		}

		if shouldDelete {
			folderPath := filepath.Join(tempBase, folderName)
			var size int64
			_ = filepath.Walk(folderPath, func(_ string, fi os.FileInfo, err error) error {
				if err == nil && fi != nil && !fi.IsDir() {
					size += fi.Size()
				}
				return nil
			})
			if err := os.RemoveAll(folderPath); err == nil {
				cleanedCount++
				freedBytes += size
			}
		}
	}

	freedFormat := formatDiskBytes(uint64(freedBytes))
	log.Printf("[TempCleaner] Cleaned %d temporary folders, freed %s", cleanedCount, freedFormat)
	return cleanedCount, freedBytes, freedFormat, nil
}

// startOrphanTempCleaner runs in background to periodically prune abandoned .temp directories
func (m *Manager) startOrphanTempCleaner() {
	// Initial delayed check 1 minute after server boot to avoid competing with startup I/O
	select {
	case <-m.stopCh:
		return
	case <-time.After(1 * time.Minute):
	}
	m.runSafeTempOrphanGC()

	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.runSafeTempOrphanGC()
		}
	}
}

func (m *Manager) runSafeTempOrphanGC() {
	count, _, freedStr, err := m.CleanTempDirs(false)
	if err != nil {
		log.Printf("[TempGC] Periodic orphan cleaner encountered error: %v", err)
	} else if count > 0 {
		log.Printf("[TempGC] Periodic scan completed: purged %d orphaned temp directories, freed %s", count, freedStr)
	}
}

func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "timeout") ||
		strings.Contains(s, "connection reset") ||
		strings.Contains(s, "no such host") ||
		strings.Contains(s, "connectex") ||
		strings.Contains(s, "connection refused") ||
		strings.Contains(s, "i/o timeout") ||
		strings.Contains(s, "network is unreachable") ||
		strings.Contains(s, "broken pipe") ||
		strings.Contains(s, "unexpected eof") ||
		strings.Contains(s, "bad gateway") ||
		strings.Contains(s, "gateway timeout") ||
		strings.Contains(s, "service unavailable") ||
		strings.Contains(s, "tls: handshake failure") ||
		strings.Contains(s, "context deadline exceeded")
}
