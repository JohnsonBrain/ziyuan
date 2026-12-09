package downloader

import (
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"ziyuan-backend/internal/model"
)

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
			if err := m.db.BatchUpdateTaskMetrics(tasksToPersist); err != nil {
				slog.Error("failed to persist task metrics batch", "tasks", len(tasksToPersist), "error", err)
			}
		}
	}
}
