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
	"strconv"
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
	return isSuspiciousHTMLBytes(buf[:n])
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
	var rangeLength int64
	var stalled atomic.Bool
	stallTimer := time.AfterFunc(directDownloadStallTimeout, func() {
		stalled.Store(true)
		cancelAttempt()
	})
	defer stallTimer.Stop()
	body := bufio.NewReader(&watchdogReader{r: resp.Body, onProgress: func() { stallTimer.Reset(directDownloadStallTimeout) }})
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		prefix, peekErr := body.Peek(512)
		if peekErr != nil && peekErr != io.EOF {
			if stalled.Load() {
				return fmt.Errorf("direct download timeout: %w", peekErr)
			}
			return peekErr
		}
		if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") || isSuspiciousHTMLBytes(prefix) {
			return fmt.Errorf("upstream returned HTML instead of a video file")
		}
	}

	if resp.StatusCode == http.StatusPartialContent && startOffset > 0 {
		contentRange := strings.Fields(resp.Header.Get("Content-Range"))
		if len(contentRange) != 2 || !strings.EqualFold(contentRange[0], "bytes") {
			return fmt.Errorf("invalid HTTP Content-Range for resumed download: %q", resp.Header.Get("Content-Range"))
		}
		rangeBounds := strings.Split(contentRange[1], "/")
		if len(rangeBounds) != 2 {
			return fmt.Errorf("invalid HTTP Content-Range for resumed download: %q", resp.Header.Get("Content-Range"))
		}
		byteRange := strings.Split(rangeBounds[0], "-")
		if len(byteRange) != 2 {
			return fmt.Errorf("invalid HTTP Content-Range for resumed download: %q", resp.Header.Get("Content-Range"))
		}
		rangeStart, startErr := strconv.ParseInt(byteRange[0], 10, 64)
		rangeEnd, endErr := strconv.ParseInt(byteRange[1], 10, 64)
		rangeTotal, totalErr := strconv.ParseInt(rangeBounds[1], 10, 64)
		if startErr != nil || endErr != nil || totalErr != nil ||
			rangeStart != startOffset || rangeEnd < rangeStart || rangeTotal <= rangeEnd {
			return fmt.Errorf("HTTP Content-Range does not match resumed offset %d: %q", startOffset, resp.Header.Get("Content-Range"))
		}
		rangeLength = rangeEnd - rangeStart + 1
		if resp.ContentLength >= 0 && resp.ContentLength != rangeLength {
			return fmt.Errorf("HTTP Content-Length %d does not match Content-Range %q", resp.ContentLength, resp.Header.Get("Content-Range"))
		}

		file, err = os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return fmt.Errorf("open partial file failed: %w", err)
		}
		totalBytes = rangeTotal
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
		size, ok := strings.CutPrefix(strings.ToLower(contentRange), "bytes */")
		totalLen, parseErr := strconv.ParseInt(size, 10, 64)
		if ok && parseErr == nil && totalLen == startOffset {
			if isSuspiciousHTML(partPath) {
				_ = os.Remove(partPath)
				return fmt.Errorf("partial file contains HTML instead of video")
			}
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
			if rangeLength > 0 && int64(n) > rangeLength-(downloaded-startOffset) {
				if err := file.Truncate(startOffset); err != nil {
					return err
				}
				return fmt.Errorf("upstream exceeded the requested byte range")
			}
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
	if err := file.Close(); err != nil {
		return err
	}

	if downloaded == 0 {
		_ = os.Remove(partPath)
		return fmt.Errorf("direct download failed: received 0 bytes from server")
	}
	if isSuspiciousHTML(partPath) {
		_ = os.Remove(partPath)
		return fmt.Errorf("upstream returned HTML error/anti-spider page instead of a video file")
	}

	if totalBytes > 0 && downloaded < totalBytes {
		return fmt.Errorf("direct download truncated: received %d of %d bytes: %w", downloaded, totalBytes, io.ErrUnexpectedEOF)
	}

	fi, statErr := os.Stat(partPath)
	if statErr != nil || fi.Size() == 0 {
		_ = os.Remove(partPath)
		return fmt.Errorf("direct download failed: output file is empty (0 bytes)")
	}

	if err := os.Rename(partPath, dstPath); err != nil {
		return fmt.Errorf("finalize direct download file failed: %w", err)
	}

	return nil
}
