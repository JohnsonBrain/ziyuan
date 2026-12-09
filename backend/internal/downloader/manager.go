package downloader

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// saveTask persists a task and logs failures. Persistence is best-effort so the
// download itself continues, but a silent failure would let the in-memory status
// drift from the database and be reverted on restart, so it must be visible.
func (m *Manager) saveTask(t *model.DownloadTask) {
	if err := m.db.SaveTask(t); err != nil {
		slog.Error("failed to persist task", "task_id", t.ID, "status", t.Status, "error", err)
	}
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
	slog.Info("global speed limit updated", "mbps", speedMB, "bytes_per_sec", bps)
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
			m.saveTask(t)
			slog.Info("recovered interrupted task", "title", t.Title, "episode", t.Episode, "status", t.Status)
		} else if t.Status == model.StatusCompleted {
			// Auto-sync real file path if .mp4 was recorded but only .ts exists
			if _, err := os.Stat(t.FilePath); err != nil {
				if realPath, _, err := m.findTaskVideoFile(t); err == nil {
					t.FilePath = realPath
					absBase, _ := filepath.Abs(settings.DownloadDir)
					if rel, err := filepath.Rel(absBase, realPath); err == nil {
						t.RelativePath = filepath.ToSlash(rel)
					}
					m.saveTask(t)
				}
			}
		}
	}

	// Clean up any stale merge temporary folders from interrupted merge jobs
	if matches, err := filepath.Glob(filepath.Join(settings.DownloadDir, ".temp", "merge_*")); err == nil {
		for _, mFolder := range matches {
			_ = os.RemoveAll(mFolder)
			slog.Info("cleaned up stale merge temp dir", "dir", mFolder)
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
					m.saveTask(t)
				}
				return abs, fi.Size(), nil
			}
		}
	}
	return "", 0, fmt.Errorf("分集 '%s' 的本地视频文件不存在: %s", t.Episode, t.FilePath)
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
				m.saveTask(existing)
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
		m.saveTask(task)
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
	m.saveTask(&initialSave)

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

func (m *Manager) checkAndTriggerAutoMerge(batchID, userID, username, title string) {
	if batchID == "" || m.isClosing() {
		return
	}
	taskIDs, claimed, err := m.db.ClaimAutoMergeBatch(batchID, userID)
	if err != nil {
		slog.Error("failed to claim auto-merge batch", "batch_id", batchID, "error", err)
		return
	}
	if !claimed || len(taskIDs) < 2 {
		return
	}

	slog.Info("all episodes completed; triggering server-side merge", "episodes", len(taskIDs), "batch_id", batchID, "title", title)
	_, mergeErr := m.MergeEpisodes(title, taskIDs, "", userID, username)
	if mergeErr != nil {
		slog.Error("auto merge failed", "title", title, "error", mergeErr)
		// ClaimAutoMergeBatch clears the batch IDs to prevent duplicate merges. If the
		// merge itself fails, restore them so a later completion/refresh can retry.
		if restoreErr := m.db.RestoreAutoMergeBatchID(batchID, taskIDs); restoreErr != nil {
			slog.Error("failed to restore auto-merge batch", "batch_id", batchID, "error", restoreErr)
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
