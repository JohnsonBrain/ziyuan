package downloader

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type WorkerPool struct {
	client       *http.Client
	concurrency  int
	speedLimiter *SpeedLimiter
}

func NewWorkerPool(concurrency int, speedLimiter ...*SpeedLimiter) *WorkerPool {
	if concurrency <= 0 {
		concurrency = 8
	}
	var limiter *SpeedLimiter
	if len(speedLimiter) > 0 {
		limiter = speedLimiter[0]
	}
	return &WorkerPool{
		client:       defaultDownloadClient,
		concurrency:  concurrency,
		speedLimiter: limiter,
	}
}

// DownloadSegments downloads all segments into tempDir with concurrency and retry
func (p *WorkerPool) DownloadSegments(
	ctx context.Context,
	playlist *M3U8Playlist,
	tempDir string,
	onProgress func(downloaded int, total int, newBytes int64, isNetworkTransfer bool),
) error {
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return fmt.Errorf("create temp dir failed: %w", err)
	}
	// An index alone cannot identify a segment after a live window moves or a
	// playlist changes. Old downloads without a fingerprint are refreshed once.
	manifestPath := filepath.Join(tempDir, "playlist.sha256")
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(playlist); err != nil {
		return err
	}
	fingerprint := fmt.Sprintf("%x", hash.Sum(nil))
	previous, err := os.ReadFile(manifestPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if string(previous) != fingerprint {
		for _, dir := range []string{tempDir, filepath.Join(tempDir, "audio")} {
			entries, err := os.ReadDir(dir)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if !entry.IsDir() && filepath.Ext(entry.Name()) == ".ts" {
					if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
						return err
					}
				}
			}
		}
		if err := os.WriteFile(manifestPath, []byte(fingerprint), 0600); err != nil {
			return err
		}
	}

	type downloadJob struct {
		seg     SegmentInfo
		keyMap  map[string][]byte
		segFile string
	}

	var jobsList []downloadJob
	for _, seg := range playlist.Segments {
		jobsList = append(jobsList, downloadJob{
			seg:     seg,
			keyMap:  playlist.KeyMap,
			segFile: filepath.Join(tempDir, fmt.Sprintf("%05d.ts", seg.Index)),
		})
	}

	if playlist.AudioPlaylist != nil && len(playlist.AudioPlaylist.Segments) > 0 {
		audioDir := filepath.Join(tempDir, "audio")
		if err := os.MkdirAll(audioDir, 0755); err != nil {
			return fmt.Errorf("create audio temp dir failed: %w", err)
		}
		for _, seg := range playlist.AudioPlaylist.Segments {
			jobsList = append(jobsList, downloadJob{
				seg:     seg,
				keyMap:  playlist.AudioPlaylist.KeyMap,
				segFile: filepath.Join(audioDir, fmt.Sprintf("%05d.ts", seg.Index)),
			})
		}
	}

	total := len(jobsList)
	var downloadedCount int32
	var firstErr error
	var errOnce sync.Once

	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var nextJob atomic.Int64
	var wg sync.WaitGroup

	for range min(p.concurrency, total) {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for {
				idx := nextJob.Add(1) - 1
				if idx >= int64(total) {
					return
				}
				job := jobsList[idx]
				select {
				case <-childCtx.Done():
					return
				default:
				}

				segFile := job.segFile

				// Clean up any stale partial temp file from previous aborted runs
				_ = os.Remove(segFile + ".tmp")

				// Check if already downloaded (breakpoint resume)
				if fi, err := os.Stat(segFile); err == nil {
					validSize := fi.Size() >= 512 || job.seg.Initialization && fi.Size() > 0
					if job.seg.Range != nil {
						validSize = fi.Size() > 0 && (job.seg.KeyURL != "" || fi.Size() == job.seg.Range.Length)
					}
					if validSize && !isSuspiciousHTML(segFile) {
						current := atomic.AddInt32(&downloadedCount, 1)
						if onProgress != nil {
							onProgress(int(current), total, fi.Size(), false)
						}
						continue
					}
					// Remove corrupt empty or suspicious HTML file so it gets properly re-downloaded
					_ = os.Remove(segFile)
				}

				bytesWritten, err := p.downloadSingleSegment(childCtx, job.seg, job.keyMap, segFile)
				if err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("segment %d failed: %w", job.seg.Index, err)
						cancel() // Instantly halt all other concurrent download workers to conserve bandwidth
					})
					return
				}

				current := atomic.AddInt32(&downloadedCount, 1)
				if onProgress != nil {
					onProgress(int(current), total, bytesWritten, true)
				}
			}
		}()
	}

	wg.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	return firstErr
}

func (p *WorkerPool) downloadSingleSegment(
	ctx context.Context,
	seg SegmentInfo,
	keyMap map[string][]byte,
	dstPath string,
) (int64, error) {
	maxRetries := 4
	var lastErr error

	for attempt := 0; attempt < maxRetries; attempt++ {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		default:
		}

		if attempt > 0 {
			// Exponential backoff with desynchronizing jitter: 350ms * 2^(attempt-1) + jitter(50~200ms)
			backoff := time.Duration(350*(1<<(attempt-1)))*time.Millisecond +
				time.Duration((seg.Index*17+attempt*43)%150+50)*time.Millisecond
			if backoff > 4*time.Second {
				backoff = 4 * time.Second
			}

			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(backoff):
			}
		}

		// Stall detector watchdog: abort segment attempt if upstream CDN stops sending bytes for 10s.
		// Using time.AfterFunc with Reset eliminates goroutines and ticker channels for every segment chunk attempt.
		attemptCtx, cancelAttempt := context.WithCancel(ctx)
		stallTimer := time.AfterFunc(10*time.Second, cancelAttempt)
		stopWatchdog := func() {
			stallTimer.Stop()
			cancelAttempt()
		}

		req, err := http.NewRequestWithContext(attemptCtx, "GET", seg.URL, nil)
		if err != nil {
			stopWatchdog()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "Mozilla/5.0")
		if seg.Range != nil {
			req.Header.Set("Range", "bytes="+seg.Range.bounds())
		}

		resp, err := p.client.Do(req)
		if err != nil {
			stopWatchdog()
			lastErr = err
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			resp.Body.Close()
			stopWatchdog()
			lastErr = fmt.Errorf("http status %d (upstream busy/rate limited)", resp.StatusCode)
			// Cool-off pause before retrying
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(1200 * time.Millisecond):
			}
			continue
		}

		if err := seg.Range.validateResponse(resp); err != nil {
			resp.Body.Close()
			stopWatchdog()
			lastErr = err
			continue
		}

		var reader io.Reader = &watchdogReader{
			r: resp.Body,
			onProgress: func() {
				stallTimer.Reset(10 * time.Second)
			},
		}
		if p.speedLimiter != nil {
			reader = &ThrottledReader{r: reader, limiter: p.speedLimiter, ctx: attemptCtx}
		}
		if seg.Range != nil && seg.Range.Length < (1<<63)-1 {
			reader = io.LimitReader(reader, seg.Range.Length+1)
		}

		partFile := dstPath + ".tmp"

		// Path A: Unencrypted segment -> Stream directly to disk using io.Copy (Zero-memory heap allocation)
		if seg.KeyURL == "" {
			tmpFile, err := os.OpenFile(partFile, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
			if err != nil {
				resp.Body.Close()
				stopWatchdog()
				lastErr = err
				continue
			}

			bufWriter := bufio.NewWriterSize(tmpFile, 64*1024)
			written, err := io.Copy(bufWriter, reader)
			if flushErr := bufWriter.Flush(); err == nil && flushErr != nil {
				err = flushErr
			}
			if closeErr := tmpFile.Close(); err == nil {
				err = closeErr
			}
			resp.Body.Close()
			stopWatchdog()

			if err != nil {
				_ = os.Remove(partFile)
				lastErr = err
				continue
			}
			if written == 0 || (seg.Range != nil && written != seg.Range.Length) || (seg.Range == nil && written < 512 && !seg.Initialization) {
				_ = os.Remove(partFile)
				lastErr = fmt.Errorf("segment payload too small or truncated (%d bytes)", written)
				continue
			}

			// Validate against upstream anti-crawler/redirect HTML pages masquerading as 200 OK
			if isSuspiciousHTML(partFile) {
				_ = os.Remove(partFile)
				lastErr = fmt.Errorf("upstream returned HTML error/anti-spider page instead of video segment")
				continue
			}

			if err := os.Rename(partFile, dstPath); err != nil {
				_ = os.Remove(partFile)
				lastErr = err
				continue
			}

			return written, nil
		}

		// Path B: Encrypted AES-128 segment -> Read into buffer, decrypt, then atomically persist.
		// The read is capped so a hostile or broken upstream cannot exhaust memory by
		// answering a single segment request with an unbounded body.
		data, err := io.ReadAll(io.LimitReader(reader, maxEncryptedSegmentBytes+1))
		resp.Body.Close()
		stopWatchdog()
		if err != nil {
			lastErr = err
			continue
		}
		if int64(len(data)) > maxEncryptedSegmentBytes {
			lastErr = fmt.Errorf("encrypted segment exceeds %d byte limit", int64(maxEncryptedSegmentBytes))
			continue
		}
		if seg.Range != nil && int64(len(data)) != seg.Range.Length {
			lastErr = fmt.Errorf("encrypted segment range length mismatch")
			continue
		}

		key, ok := keyMap[seg.KeyURL]
		if !ok || len(key) != 16 {
			lastErr = fmt.Errorf("missing or invalid 16-byte AES-128 key for %s (len: %d)", seg.KeyURL, len(key))
			continue
		}

		decrypted, err := DecryptAES128(data, key, seg.IV)
		if err != nil {
			lastErr = fmt.Errorf("decrypt aes128 failed: %w", err)
			continue
		}
		data = decrypted

		if len(data) == 0 || seg.Range == nil && len(data) < 512 && !seg.Initialization {
			lastErr = fmt.Errorf("decrypted segment payload too small (%d bytes)", len(data))
			continue
		}

		if isSuspiciousHTMLBytes(data) {
			lastErr = fmt.Errorf("upstream returned HTML error/anti-spider page instead of video segment")
			continue
		}

		if err := os.WriteFile(partFile, data, 0644); err != nil {
			_ = os.Remove(partFile)
			lastErr = err
			continue
		}

		if err := os.Rename(partFile, dstPath); err != nil {
			_ = os.Remove(partFile)
			lastErr = err
			continue
		}

		return int64(len(data)), nil
	}

	return 0, lastErr
}
