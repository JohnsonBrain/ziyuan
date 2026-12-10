package downloader

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// isSuspiciousHTML checks if a small downloaded chunk contains HTML tags indicating an anti-spider or error page
func isSuspiciousHTML(filePath string) bool {
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	if n > 0 {
		lower := strings.ToLower(string(buf[:n]))
		return strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") || strings.Contains(lower, "<script")
	}
	return false
}

func isSuspiciousHTMLBytes(data []byte) bool {
	limit := len(data)
	if limit == 0 {
		return false
	}
	if limit > 512 {
		limit = 512
	}
	lower := strings.ToLower(string(data[:limit]))
	return strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") || strings.Contains(lower, "<script")
}

// IsDirectVideoURL detects whether a media URL points to a standalone video stream file (.mp4, .mkv, .webm, .mov, .flv, .avi, .m4v) rather than an HLS M3U8 playlist.
func IsDirectVideoURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	path := strings.ToLower(u.Path)
	return strings.HasSuffix(path, ".mp4") ||
		strings.HasSuffix(path, ".mkv") ||
		strings.HasSuffix(path, ".webm") ||
		strings.HasSuffix(path, ".mov") ||
		strings.HasSuffix(path, ".flv") ||
		strings.HasSuffix(path, ".avi") ||
		strings.HasSuffix(path, ".m4v")
}

// DownloadDirectFile downloads a standalone video file directly with HTTP Range resumption and token-bucket bandwidth pacing.
func (p *WorkerPool) DownloadDirectFile(
	ctx context.Context,
	rawURL string,
	dstPath string,
	onProgress func(downloadedBytes int64, totalBytes int64, newBytes int64),
) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create destination dir failed: %w", err)
	}

	partPath := dstPath + ".part"

	var startOffset int64 = 0
	if fi, err := os.Stat(partPath); err == nil {
		startOffset = fi.Size()
	}

	// Per-attempt cancellable context: lets the stall watchdog abort a dead upstream
	// without imposing a total download duration limit on healthy long transfers.
	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	defer cancelAttempt()

	req, err := http.NewRequestWithContext(attemptCtx, "GET", rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	if startOffset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", startOffset))
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var file *os.File
	var totalBytes int64

	if resp.StatusCode == http.StatusPartialContent && startOffset > 0 {
		file, err = os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return fmt.Errorf("open partial file failed: %w", err)
		}
		if resp.ContentLength > 0 {
			totalBytes = startOffset + resp.ContentLength
		} else {
			totalBytes = 0
		}
	} else if resp.StatusCode == http.StatusOK {
		file, err = os.Create(partPath)
		if err != nil {
			return fmt.Errorf("create file failed: %w", err)
		}
		startOffset = 0
		if resp.ContentLength > 0 {
			totalBytes = resp.ContentLength
		} else {
			totalBytes = 0
		}
	} else if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && startOffset > 0 {
		contentRange := resp.Header.Get("Content-Range")
		var totalLen int64
		// Standard HTTP 416 Content-Range format: "bytes */<totalLength>"
		if _, scanErr := fmt.Sscanf(contentRange, "bytes */%d", &totalLen); scanErr == nil && totalLen > 0 && totalLen == startOffset {
			// The local .part file already contains the complete payload. Windows refuses to
			// rename over an existing file, so drop any stale destination first and treat a
			// failed rename as an error: returning success here would mark the task completed
			// while dstPath never materialised.
			_ = os.Remove(dstPath)
			if renameErr := os.Rename(partPath, dstPath); renameErr != nil {
				return fmt.Errorf("finalize completed partial file failed: %w", renameErr)
			}
			if onProgress != nil {
				onProgress(startOffset, startOffset, 0)
			}
			return nil
		}
		// Stale, oversized, or corrupted .part file: purge it so retry can download fresh
		_ = os.Remove(partPath)
		return fmt.Errorf("HTTP 416 range not satisfiable (stale .part purged): %s (local offset: %d)", contentRange, startOffset)
	} else {
		return fmt.Errorf("download failed with HTTP status %d", resp.StatusCode)
	}
	defer file.Close()

	if onProgress != nil {
		onProgress(startOffset, totalBytes, 0)
	}

	// Stall watchdog: abort only after a period of zero received bytes. Any progress
	// resets the timer, so multi-hour downloads are no longer capped by a total timeout.
	var stalled atomic.Bool
	stallTimer := time.AfterFunc(directDownloadStallTimeout, func() {
		stalled.Store(true)
		cancelAttempt()
	})
	defer stallTimer.Stop()

	body := &watchdogReader{
		r: resp.Body,
		onProgress: func() {
			stallTimer.Reset(directDownloadStallTimeout)
		},
	}

	throttled := &ThrottledReader{r: body, limiter: p.speedLimiter, ctx: attemptCtx}
	bufWriter := bufio.NewWriterSize(file, 64*1024)

	buf := make([]byte, 32*1024)
	downloaded := startOffset

	for {
		select {
		case <-ctx.Done():
			_ = bufWriter.Flush()
			return ctx.Err()
		default:
		}

		n, rErr := throttled.Read(buf)
		if n > 0 {
			if _, wErr := bufWriter.Write(buf[:n]); wErr != nil {
				return wErr
			}
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, totalBytes, int64(n))
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			_ = bufWriter.Flush()
			if stalled.Load() {
				// Contains "timeout" so the manager treats it as a transient error and
				// retries with HTTP Range resume from the current .part offset.
				return fmt.Errorf("direct download timeout: upstream sent no data for %s", directDownloadStallTimeout)
			}
			return rErr
		}
	}

	if err := bufWriter.Flush(); err != nil {
		return err
	}
	_ = file.Close()

	if downloaded == 0 {
		_ = os.Remove(partPath)
		return fmt.Errorf("direct download failed: received 0 bytes from server")
	}

	if totalBytes > 0 && downloaded < totalBytes {
		return fmt.Errorf("direct download truncated: received %d of %d bytes", downloaded, totalBytes)
	}

	fi, statErr := os.Stat(partPath)
	if statErr != nil || fi.Size() == 0 {
		_ = os.Remove(partPath)
		return fmt.Errorf("direct download failed: output file is empty (0 bytes)")
	}

	_ = os.Remove(dstPath)
	if err := os.Rename(partPath, dstPath); err != nil {
		return fmt.Errorf("finalize direct download file failed: %w", err)
	}

	return nil
}
