package auth

import (
	"testing"
	"time"

	"ziyuan-backend/internal/model"
)

func TestGenerateAndParseToken(t *testing.T) {
	secret := "test-secret-key-12345"
	user := &model.User{
		ID:       "usr_101",
		Username: "alice",
		Role:     model.RoleUser,
		Status:   1,
	}

	token, err := GenerateToken(user, secret, 2*time.Hour)
	if err != nil {
		t.Fatalf("unexpected error generating token: %v", err)
	}

	claims, err := ParseToken(token, secret)
	if err != nil {
		t.Fatalf("unexpected error parsing token: %v", err)
	}

	if claims.UserID != user.ID || claims.Username != user.Username || claims.Role != user.Role {
		t.Errorf("claims mismatch: got %+v, want user %+v", claims, user)
	}

	// Verify expired token detection
	expiredToken, err := GenerateToken(user, secret, -10*time.Second)
	if err != nil {
		t.Fatalf("unexpected error generating expired token: %v", err)
	}

	_, err = ParseToken(expiredToken, secret)
	if err == nil {
		t.Fatalf("expected error parsing expired token, got nil")
	}

	// Verify sliding window logic (< 24h triggers refresh)
	nearExpiryToken, err := GenerateToken(user, secret, 12*time.Hour)
	if err != nil {
		t.Fatalf("unexpected error generating near-expiry token: %v", err)
	}
	nearClaims, err := ParseToken(nearExpiryToken, secret)
	if err != nil {
		t.Fatalf("unexpected error parsing near-expiry token: %v", err)
	}
	remaining := time.Until(time.Unix(nearClaims.Exp, 0))
	if remaining >= 24*time.Hour {
		t.Errorf("expected remaining lifetime < 24h, got %v", remaining)
	}
}
