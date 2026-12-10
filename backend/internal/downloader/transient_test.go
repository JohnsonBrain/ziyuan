package downloader

import (
	"errors"
	"testing"
)

func TestIsTransientNetworkError(t *testing.T) {
	transient := []string{
		"dial tcp: i/o timeout",
		"read: connection reset by peer",
		"lookup host: no such host",
		"connectex: No connection could be made because the target machine actively refused it",
		"connection refused",
		"network is unreachable",
		"write: broken pipe",
		"unexpected EOF",
		"502 Bad Gateway",
		"504 Gateway Timeout",
		"503 Service Unavailable",
		"tls: handshake failure",
		"context deadline exceeded",
		"TIMEOUT",
	}
	for _, m := range transient {
		if !isTransientNetworkError(errors.New(m)) {
			t.Errorf("expected %q to be treated as transient", m)
		}
	}

	permanent := []string{
		"404 Not Found",
		"segment count mismatch",
		"invalid URL",
		"unauthorized",
	}
	for _, m := range permanent {
		if isTransientNetworkError(errors.New(m)) {
			t.Errorf("expected %q to be treated as permanent", m)
		}
	}

	if isTransientNetworkError(nil) {
		t.Error("expected nil error to be treated as non-transient")
	}
}
