package downloader

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// SpeedLimiter provides a thread-safe token bucket rate limiter for global download bandwidth throttling.
type SpeedLimiter struct {
	mu          sync.Mutex
	bytesPerSec int64
	tokens      float64
	burst       float64
	lastTime    time.Time
}

func NewSpeedLimiter(bytesPerSec int64) *SpeedLimiter {
	burst := float64(bytesPerSec)
	if burst < 512*1024 {
		burst = 512 * 1024
	}
	return &SpeedLimiter{
		bytesPerSec: bytesPerSec,
		tokens:      burst,
		burst:       burst,
		lastTime:    time.Now(),
	}
}

func (l *SpeedLimiter) SetRate(bytesPerSec int64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bytesPerSec = bytesPerSec
	burst := float64(bytesPerSec)
	if burst < 512*1024 {
		burst = 512 * 1024
	}
	l.burst = burst
	if l.tokens > burst {
		l.tokens = burst
	}
}

func (l *SpeedLimiter) Wait(ctx context.Context, n int) error {
	if l == nil || n <= 0 {
		return nil
	}
	l.mu.Lock()
	if l.bytesPerSec <= 0 {
		l.mu.Unlock()
		return nil
	}

	for {
		now := time.Now()
		elapsed := now.Sub(l.lastTime).Seconds()
		l.lastTime = now

		l.tokens += elapsed * float64(l.bytesPerSec)
		if l.tokens > l.burst {
			l.tokens = l.burst
		}

		needed := float64(n)
		if l.tokens >= needed {
			l.tokens -= needed
			l.mu.Unlock()
			return nil
		}

		deficit := needed - l.tokens
		waitTime := time.Duration(deficit / float64(l.bytesPerSec) * float64(time.Second))
		if waitTime > 500*time.Millisecond {
			waitTime = 500 * time.Millisecond
		}
		l.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitTime):
		}

		l.mu.Lock()
		if l.bytesPerSec <= 0 {
			l.mu.Unlock()
			return nil
		}
	}
}

// ThrottledReader paces reading from an underlying io.Reader according to SpeedLimiter.
type ThrottledReader struct {
	r       io.Reader
	limiter *SpeedLimiter
	ctx     context.Context
}

func (tr *ThrottledReader) Read(p []byte) (int, error) {
	if tr.limiter == nil {
		return tr.r.Read(p)
	}
	// Pace in chunks of up to 64KB for fine-grained smoothing
	maxChunk := 64 * 1024
	toRead := len(p)
	if toRead > maxChunk {
		toRead = maxChunk
	}
	n, err := tr.r.Read(p[:toRead])
	if n > 0 {
		if waitErr := tr.limiter.Wait(tr.ctx, n); waitErr != nil {
			return n, waitErr
		}
	}
	return n, err
}

// Only time blocked network reads. Local writes and waits for shared bandwidth
// can legitimately take longer than the upstream stall timeout.
type watchdogReader struct {
	r       io.Reader
	timeout time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
}

func (w *watchdogReader) Read(p []byte) (int, error) {
	if w.timer == nil {
		w.timer = time.AfterFunc(w.timeout, w.cancel)
	} else {
		w.timer.Reset(w.timeout)
	}
	n, err := w.r.Read(p)
	if !w.timer.Stop() {
		return n, fmt.Errorf("upstream read timeout after %s: %w", w.timeout, context.DeadlineExceeded)
	}
	return n, err
}
