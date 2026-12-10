package downloader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"

	"github.com/google/uuid"
)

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
