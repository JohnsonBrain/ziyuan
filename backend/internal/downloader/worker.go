package downloader

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ziyuan-backend/internal/crawler"
)

func safeDownloadDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	baseDialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	allowPrivate := os.Getenv("ALLOW_PRIVATE_NETWORKS") == "true"
	if !allowPrivate && !crawler.IsConfiguredEnvProxy(addr) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid address format: %w", err)
		}

		safeIP, err := crawler.LookupSafeIP(ctx, host)
		if err != nil {
			return nil, err
		}

		// Directly dial the validated safe IP to eliminate TOCTOU and redundant DNS lookups
		return baseDialer.DialContext(ctx, network, net.JoinHostPort(safeIP.String(), port))
	}

	return baseDialer.DialContext(ctx, network, addr)
}

// newDownloadTransport builds a pooled transport for high-concurrency TS segment
// downloads with SSRF protection. Reusing connections drastically reduces TLS handshake
// overhead and prevents port exhaustion.
func newDownloadTransport(insecureTLS bool) *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           safeDownloadDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          300,
		MaxIdleConnsPerHost:   100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		DisableCompression:    true, // TS segments are already compressed video bitstreams; disable transparent gzip
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: insecureTLS,
		},
	}
}

var (
	// strictDownloadTransport verifies every server certificate.
	strictDownloadTransport = newDownloadTransport(false)
	// insecureDownloadTransport is only used as a fallback for hosts that cannot present
	// a valid certificate chain (common for third-party CMS media hosts).
	insecureDownloadTransport = newDownloadTransport(true)

	// defaultDownloadTransport prefers certificate verification and degrades to an
	// unverified connection only for the specific hosts that fail verification.
	defaultDownloadTransport http.RoundTripper = crawler.NewTLSFallbackTransport(strictDownloadTransport, insecureDownloadTransport)
)

// defaultDownloadClient intentionally has no total Client.Timeout: net/http applies
// Client.Timeout to the whole response body read, which would abort any direct MP4
// download lasting longer than the timeout. Connection/TLS/header phases are bounded
// by the transport settings above, and stalled bodies are aborted by the per-attempt
// watchdog readers in both segment and direct-file download paths.
var defaultDownloadClient = &http.Client{
	Transport: defaultDownloadTransport,
}

// directDownloadStallTimeout is how long a direct file download may go without
// receiving a single byte before the attempt is aborted and retried with Range resume.
const directDownloadStallTimeout = 30 * time.Second

// maxEncryptedSegmentBytes bounds the in-memory buffer used for AES-128 segments. A
// segment is expected to be a few megabytes; without a cap a misbehaving CDN could stream
// gigabytes into one allocation.
const maxEncryptedSegmentBytes = 64 << 20 // 64 MiB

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
	if tr.limiter == nil || tr.limiter.bytesPerSec <= 0 {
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

// watchdogReader triggers a callback to reset read activity deadlines on data receipt
type watchdogReader struct {
	r          io.Reader
	onProgress func()
}

func (w *watchdogReader) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 && w.onProgress != nil {
		w.onProgress()
	}
	return n, err
}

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

	jobs := make(chan downloadJob, total)
	for _, job := range jobsList {
		jobs <- job
	}
	close(jobs)

	var wg sync.WaitGroup

	for i := 0; i < p.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for job := range jobs {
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
					if fi.Size() >= 512 && !isSuspiciousHTML(segFile) {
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

		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			resp.Body.Close()
			stopWatchdog()
			lastErr = fmt.Errorf("http status %d", resp.StatusCode)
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
			tmpFile.Close()
			resp.Body.Close()
			stopWatchdog()

			if err != nil {
				_ = os.Remove(partFile)
				lastErr = err
				continue
			}
			if written < 512 {
				_ = os.Remove(partFile)
				lastErr = fmt.Errorf("segment payload too small or truncated (%d bytes)", written)
				continue
			}

			// Validate against upstream anti-crawler/redirect HTML pages masquerading as 200 OK
			if written < 4096 && isSuspiciousHTML(partFile) {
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

		if len(data) < 512 {
			lastErr = fmt.Errorf("decrypted segment payload too small (%d bytes)", len(data))
			continue
		}

		if len(data) < 4096 && isSuspiciousHTMLBytes(data) {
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
