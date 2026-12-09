package storage

import (
	"strings"
	"testing"
)

func TestGenerateRandomPassword(t *testing.T) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	for _, n := range []int{1, 16, 64} {
		pw, err := generateRandomPassword(n)
		if err != nil {
			t.Fatalf("generateRandomPassword(%d) error: %v", n, err)
		}
		if len(pw) != n {
			t.Fatalf("expected length %d, got %d (%q)", n, len(pw), pw)
		}
		for _, r := range pw {
			if !strings.ContainsRune(alphabet, r) {
				t.Fatalf("password %q contains disallowed rune %q", pw, r)
			}
		}
	}

	a, err := generateRandomPassword(32)
	if err != nil {
		t.Fatalf("generating first password: %v", err)
	}
	b, err := generateRandomPassword(32)
	if err != nil {
		t.Fatalf("generating second password: %v", err)
	}
	if a == b {
		t.Fatalf("two generated passwords are identical: %q", a)
	}
}
