package crawler

import (
	"crypto/x509"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
)

// maxInsecureFallbackHosts caps how many distinct hosts may be remembered as
// "certificate broken, connect without verification". They are remembered for the
// lifetime of the process, so an unbounded set would leak memory on hostile inputs.
const maxInsecureFallbackHosts = 512

// IsTLSCertificateError reports whether err was produced by TLS certificate verification.
func IsTLSCertificateError(err error) bool {
	if err == nil {
		return false
	}
	var unknownAuthority x509.UnknownAuthorityError
	var hostnameError x509.HostnameError
	var invalidError x509.CertificateInvalidError
	var systemRootsError x509.SystemRootsError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostnameError) ||
		errors.As(err, &invalidError) || errors.As(err, &systemRootsError) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "x509:") || strings.Contains(msg, "certificate")
}

// tlsFallbackTransport verifies certificates by default and transparently retries hosts
// that cannot present a valid chain (many CMS media hosts run self-signed or expired
// certificates). The fallback is remembered per host so the failed handshake is paid once.
type tlsFallbackTransport struct {
	strict   *http.Transport
	insecure *http.Transport
	mu       sync.Mutex
	allowed  map[string]struct{}
}

// NewTLSFallbackTransport wraps a certificate-verifying transport. Certificate
// validation stays strict unless ALLOW_INSECURE_TLS=true is explicitly configured.
// Operators may set DISABLE_TLS_FALLBACK=true to prohibit fallback even when enabled.
func NewTLSFallbackTransport(strict, insecure *http.Transport) http.RoundTripper {
	return &tlsFallbackTransport{
		strict:   strict,
		insecure: insecure,
		allowed:  make(map[string]struct{}),
	}
}

func (t *tlsFallbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	allowFallback := strings.TrimSpace(strings.ToLower(os.Getenv("ALLOW_INSECURE_TLS")))
	disableFallback := strings.TrimSpace(strings.ToLower(os.Getenv("DISABLE_TLS_FALLBACK")))
	if (allowFallback != "true" && allowFallback != "1") || disableFallback == "true" || disableFallback == "1" {
		return t.strict.RoundTrip(req)
	}

	host := req.URL.Hostname()
	t.mu.Lock()
	_, ok := t.allowed[host]
	t.mu.Unlock()
	if ok {
		return t.insecure.RoundTrip(req)
	}

	resp, err := t.strict.RoundTrip(req)
	if err == nil || !IsTLSCertificateError(err) {
		return resp, err
	}
	// Only retry when the request body can be replayed (all download requests are GET).
	if req.Body != nil && req.GetBody == nil {
		return resp, err
	}

	t.mu.Lock()
	if len(t.allowed) >= maxInsecureFallbackHosts {
		t.mu.Unlock()
		slog.Warn("TLS certificate verification failed; insecure fallback host limit reached, refusing to downgrade",
			"host", host, "error", err, "limit", maxInsecureFallbackHosts)
		return resp, err
	}
	t.allowed[host] = struct{}{}
	t.mu.Unlock()
	slog.Warn("TLS certificate verification failed; using an unverified connection for this host",
		"host", host, "error", err)

	if req.GetBody != nil {
		if body, bodyErr := req.GetBody(); bodyErr == nil {
			req = req.Clone(req.Context())
			req.Body = body
		}
	}
	return t.insecure.RoundTrip(req)
}
