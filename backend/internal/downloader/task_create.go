package downloader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/google/uuid"
)

// CreateTask creates and queues a new download task inside a user-isolated series folder
func (m *Manager) CreateTask(title, episode, sourceName, sourceURL, userID, username string) (*model.DownloadTask, error) {
	if strings.TrimSpace(episode) == "" {
		episode = "正片"
	}
	tasks, err := m.CreateTasksBatch(title, sourceName, userID, username, []model.Episode{{Name: episode, URL: sourceURL}})
	if err != nil {
		return nil, err
	}
	return tasks[0], nil
}

// CreateTasksBatch creates and queues multiple download tasks in an atomic SQLite transaction
func (m *Manager) CreateTasksBatch(title, sourceName, userID, username string, episodes []model.Episode, autoMerge ...bool) ([]*model.DownloadTask, error) {
	shouldMerge := len(autoMerge) > 0 && autoMerge[0]
	return m.CreateTasksBatchWithBatchID(title, sourceName, userID, username, episodes, shouldMerge, "", false)
}

// CreateTasksBatchWithBatchID creates and queues download tasks with optional shared AutoMergeBatchID
func (m *Manager) CreateTasksBatchWithBatchID(title, sourceName, userID, username string, episodes []model.Episode, autoMerge bool, customBatchID string, moreEpisodes bool) ([]*model.DownloadTask, error) {
	if len(episodes) == 0 {
		return nil, nil
	}

	m.controlMu.Lock()
	defer m.controlMu.Unlock()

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

	seriesDir, err := filepath.Abs(filepath.Join(settings.DownloadDir, cleanUser, cleanTitle))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(seriesDir, 0755); err != nil {
		return nil, err
	}

	customBatchID = strings.TrimSpace(customBatchID)
	shouldAutoMerge := (autoMerge && len(episodes) >= 2) || (autoMerge && customBatchID != "")
	var batchID string
	if shouldAutoMerge {
		if customBatchID != "" {
			batchID = customBatchID
		} else {
			batchID = "amb_" + uuid.New().String()[:12]
		}
		if strings.HasPrefix(batchID, storage.PendingBatchPrefix) {
			return nil, fmt.Errorf("无效的合并批次号")
		}
		if moreEpisodes {
			batchID = storage.PendingBatchPrefix + batchID
		}
	}

	now := time.Now()
	var tasks []*model.DownloadTask
	var newTasks []*model.DownloadTask
	var reusedIDs []string

	reserved, err := seriesOutputStems(m.db, seriesDir, filepath.ToSlash(filepath.Join(cleanUser, cleanTitle)))
	if err != nil {
		return nil, err
	}
	names := make([]string, len(episodes))
	for idx, ep := range episodes {
		names[idx] = strings.TrimSpace(ep.Name)
		if names[idx] == "" {
			names[idx] = fmt.Sprintf("第%d集", idx+1)
		}
	}
	active, err := m.db.ActiveTasksByEpisode(userID, title, names)
	if err != nil {
		return nil, err
	}
	seenBatchEpisodes := make(map[string]*model.DownloadTask)

	for idx, ep := range episodes {
		cleanEpName := names[idx]
		// Deduplicate within the current batch: if the same episode was already added in this batch, reuse it
		if existingInBatch, ok := seenBatchEpisodes[cleanEpName]; ok {
			tasks = append(tasks, existingInBatch)
			continue
		}

		// Deduplicate: if an active task (pending, downloading, merging) already exists for this episode, reuse it
		if existing := active[cleanEpName]; existing != nil {
			if batchID != "" && existing.AutoMergeBatchID != batchID {
				existing.AutoMergeBatchID = batchID
				reusedIDs = append(reusedIDs, existing.ID)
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
		outPath := allocateOutputPath(filepath.Join(seriesDir, filename), reserved)
		filename = filepath.Base(outPath)
		relPath := filepath.ToSlash(filepath.Join(cleanUser, cleanTitle, filename))
		tempDir := filepath.Join(settings.DownloadDir, ".temp", taskID)

		taskCreatedAt := now.Add(time.Duration(idx) * time.Millisecond)
		t := &model.DownloadTask{
			ID:               taskID,
			UserID:           userID,
			Username:         username,
			Title:            title,
			Episode:          cleanEpName,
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

	if err := m.db.SaveDownloadBatch(newTasks, reusedIDs, batchID, userID, title); err != nil {
		return nil, err
	}
	if len(reusedIDs) > 0 {
		m.mu.Lock()
		for _, id := range reusedIDs {
			if at := m.activeTasks[id]; at != nil {
				at.mu.Lock()
				at.task.AutoMergeBatchID = batchID
				at.mu.Unlock()
			}
		}
		m.mu.Unlock()
		m.scheduleAutoMerge(batchID, userID, username, title)
	}
	if len(newTasks) > 0 {
		m.TriggerSchedule()
	}

	return tasks, nil
}
