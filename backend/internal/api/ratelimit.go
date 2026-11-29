package api

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type ipHistory struct {
	timestamps []time.Time
	lastSeen   time.Time
}

// RateLimiter implements an in-memory sliding window rate limiter
type RateLimiter struct {
	mu       sync.Mutex
	history  map[string]*ipHistory
	limit    int
	window   time.Duration
	stopChan chan struct{}
}

// NewRateLimiter creates and initializes a sliding window rate limiter
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	rl := &RateLimiter{
		history:  make(map[string]*ipHistory),
		limit:    limit,
		window:   window,
		stopChan: make(chan struct{}),
	}

	// Periodically clean up stale client IPs to prevent memory leaks
	go rl.cleanupLoop()

	return rl
}

func (rl *RateLimiter) cleanupLoop() {
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			rl.cleanup()
		case <-rl.stopChan:
			return
		}
	}
}

func (rl *RateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	for ip, h := range rl.history {
		if now.Sub(h.lastSeen) > rl.window*2 {
			delete(rl.history, ip)
		}
	}
}

func (rl *RateLimiter) getClientIP(c *gin.Context) string {
	ip := c.ClientIP()
	if ip == "" {
		return "unknown"
	}
	return ip
}

// Middleware returns a Gin HandlerFunc enforcing the rate limit
func (rl *RateLimiter) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := rl.getClientIP(c)
		now := time.Now()

		rl.mu.Lock()
		h, exists := rl.history[ip]
		if !exists {
			h = &ipHistory{
				timestamps: make([]time.Time, 0, rl.limit),
			}
			rl.history[ip] = h
		}
		h.lastSeen = now

		// Evict timestamps outside current sliding window
		cutoff := now.Add(-rl.window)
		valid := h.timestamps[:0]
		for _, ts := range h.timestamps {
			if ts.After(cutoff) {
				valid = append(valid, ts)
			}
		}
		h.timestamps = valid

		remaining := rl.limit - len(h.timestamps)
		if remaining <= 0 {
			// Limit exceeded
			oldest := h.timestamps[0]
			retryAfter := int((rl.window - now.Sub(oldest)).Seconds())
			if retryAfter < 1 {
				retryAfter = 1
			}
			rl.mu.Unlock()

			c.Header("Retry-After", fmt.Sprintf("%d", retryAfter))
			c.Header("X-RateLimit-Limit", fmt.Sprintf("%d", rl.limit))
			c.Header("X-RateLimit-Remaining", "0")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"code":    429,
				"message": fmt.Sprintf("操作过于频繁，请在 %d 秒后重试", retryAfter),
			})
			return
		}

		// Record current request
		h.timestamps = append(h.timestamps, now)
		remaining--
		rl.mu.Unlock()

		c.Header("X-RateLimit-Limit", fmt.Sprintf("%d", rl.limit))
		c.Header("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))
		c.Next()
	}
}
