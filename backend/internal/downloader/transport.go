package downloader

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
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
