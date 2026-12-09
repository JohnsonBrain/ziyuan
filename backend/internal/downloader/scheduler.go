package downloader

import (
	"log/slog"
	"time"
)

// scheduleNext checks if there are free task slots and starts pending tasks
func (m *Manager) scheduleNext() {
	if m.isClosing() {
		return
	}

	if err := m.CheckDiskSpaceGuard(); err != nil {
		slog.Warn("disk space guard warning; pausing task dispatch", "error", err)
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
				slog.Warn("start task failed", "task_id", t.ID, "error", err)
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
