package downloader

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestWatchdogExcludesBandwidthWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		limiter := NewSpeedLimiter(1)
		limiter.tokens = 0
		body := &watchdogReader{r: bytes.NewBufferString("ok"), timeout: time.Second, cancel: cancel}
		reader := &ThrottledReader{r: body, limiter: limiter, ctx: ctx}
		start := time.Now()
		got, err := io.ReadAll(reader)
		if err != nil || string(got) != "ok" || time.Since(start) < 2*time.Second || ctx.Err() != nil {
			t.Fatalf("throttled read %q after %s: %v, ctx %v", got, time.Since(start), err, ctx.Err())
		}
	})
}

func TestWatchdogStopsBlockedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, w := io.Pipe()
		defer r.Close()
		defer w.Close()
		body := &watchdogReader{r: r, timeout: time.Second, cancel: func() { _ = w.CloseWithError(context.Canceled) }}
		start := time.Now()
		_, err := body.Read(make([]byte, 1))
		if !isTransientNetworkError(err) || time.Since(start) != time.Second {
			t.Fatalf("expected retryable read timeout, got %v after %s", err, time.Since(start))
		}
	})
}

func TestThrottledReaderConcurrentRateUpdates(t *testing.T) {
	limiter := NewSpeedLimiter(1 << 30)
	data := bytes.Repeat([]byte{0x47}, 2<<20)
	reader := &ThrottledReader{r: bytes.NewReader(data), limiter: limiter, ctx: context.Background()}
	var wg sync.WaitGroup
	finished := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-finished:
				return
			default:
				limiter.SetRate(0)
				limiter.SetRate(1 << 30)
			}
		}
	}()
	got, err := io.ReadAll(reader)
	close(finished)
	wg.Wait()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("concurrent rate updates changed downloaded data: %v", err)
	}
}
