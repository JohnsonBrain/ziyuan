package crawler

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTLSFallbackRequiresExplicitOptIn(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	t.Setenv("ALLOW_INSECURE_TLS", "")
	t.Setenv("DISABLE_TLS_FALLBACK", "")

	strict := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	insecure := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer strict.CloseIdleConnections()
	defer insecure.CloseIdleConnections()
	client := &http.Client{Transport: NewTLSFallbackTransport(strict, insecure)}
	resp, err := client.Get(server.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("untrusted certificate was accepted without explicit opt-in")
	}

	t.Setenv("ALLOW_INSECURE_TLS", "true")
	resp, err = client.Get(server.URL)
	if err != nil {
		t.Fatalf("explicit opt-in did not enable the compatibility fallback: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("fallback status = %d, want 204", resp.StatusCode)
	}

	t.Setenv("DISABLE_TLS_FALLBACK", "true")
	resp, err = client.Get(server.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("DISABLE_TLS_FALLBACK did not take precedence over opt-in")
	}
}
