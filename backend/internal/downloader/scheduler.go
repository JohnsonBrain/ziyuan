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
	if err != nil {
		slog.Error("cannot read scheduler settings", "error", err)
		m.scheduleRetry(5 * time.Second)
		return
	}
	maxConcurrent := 3
	if settings.MaxConcurrentTasks > 0 {
		maxConcurrent = settings.MaxConcurrentTasks
	}

	m.mu.Lock()
	activeCount := len(m.activeTasks)
	if activeCount >= maxConcurrent {
		m.mu.Unlock()
		return
	}
	slots := maxConcurrent - activeCount
	now := time.Now()
	excluded := make(map[string]bool, activeCount+len(m.retryWaitUntil))
	for id := range m.activeTasks {
		excluded[id] = true
	}
	var earliestCooldown time.Time
	for id, until := range m.retryWaitUntil {
		if !now.Before(until) {
			delete(m.retryWaitUntil, id)
			continue
		}
		excluded[id] = true
		if earliestCooldown.IsZero() || until.Before(earliestCooldown) {
			earliestCooldown = until
		}
	}
	m.mu.Unlock()

	ids, err := m.db.PendingTaskIDs(slots, excluded)
	if err != nil {
		slog.Error("cannot read pending tasks", "error", err)
		m.scheduleRetry(5 * time.Second)
		return
	}
	for _, id := range ids {
		if m.GetActiveTaskCount() >= maxConcurrent {
			return
		}
		if err := m.StartTask(id); err != nil {
			slog.Warn("start task failed", "task_id", id, "error", err)
			m.scheduleRetry(time.Second)
			return
		}
	}

	if len(ids) < slots && !earliestCooldown.IsZero() {
		m.scheduleRetry(max(time.Millisecond, time.Until(earliestCooldown)))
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
