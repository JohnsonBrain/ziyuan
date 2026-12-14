package downloader

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
)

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
