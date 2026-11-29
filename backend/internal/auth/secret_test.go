package auth

import "testing"

// The fallback used to be a hard-coded constant, which made session and media tokens
// forgeable whenever the persisted secret was missing or unreadable.
func TestDefaultJWTSecretIsNotAConstant(t *testing.T) {
	if DefaultJWTSecret == "zy-secret-key-2026-safe-default" {
		t.Fatal("fallback secret is still the hard-coded default")
	}
	if len(DefaultJWTSecret) < 32 {
		t.Fatalf("fallback secret is only %d chars, want at least 32", len(DefaultJWTSecret))
	}
}

func TestResolveSecretTrimsAndFallsBack(t *testing.T) {
	if got := ResolveSecret("  "); got != DefaultJWTSecret {
		t.Fatalf("blank secret = %q, want the per-process fallback", got)
	}
	if got := ResolveSecret(" configured "); got != "configured" {
		t.Fatalf("configured secret = %q, want it trimmed", got)
	}
}
