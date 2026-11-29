package crawler

import (
	"crypto/x509"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
)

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
	allowed  sync.Map
}

// NewTLSFallbackTransport wraps a certificate-verifying transport with an unverified
// fallback that is only used for hosts whose certificate failed to validate.
func NewTLSFallbackTransport(strict, insecure *http.Transport) http.RoundTripper {
	return &tlsFallbackTransport{strict: strict, insecure: insecure}
}

func (t *tlsFallbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	if _, ok := t.allowed.Load(host); ok {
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

	t.allowed.Store(host, struct{}{})
	log.Printf("[TLS] Certificate verification failed for %s (%v); using an unverified connection for this host", host, err)
	if req.GetBody != nil {
		if body, bodyErr := req.GetBody(); bodyErr == nil {
			req = req.Clone(req.Context())
			req.Body = body
		}
	}
	return t.insecure.RoundTrip(req)
}
