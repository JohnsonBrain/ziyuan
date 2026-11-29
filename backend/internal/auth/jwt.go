package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"ziyuan-backend/internal/model"

	"golang.org/x/crypto/bcrypt"
)

// HashPassword hashes a plain text password using bcrypt
func HashPassword(password string) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(bytes), err
}

// CheckPassword compares a bcrypt hashed password with its plain text version
func CheckPassword(hash, password string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}

// DefaultJWTSecret is a per-process random fallback signing key, used only when the
// persisted secret cannot be read or is empty. It used to be a hard-coded constant, so
// anyone who knew it could mint an admin token in exactly that window.
var DefaultJWTSecret = randomSecret()

func randomSecret() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand does not fail on supported platforms; keep the process running
		// with a value that at least differs on every start.
		return fmt.Sprintf("fallback-%d-%d", time.Now().UnixNano(), os.Getpid())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// ResolveSecret returns the key to sign or verify with: the persisted secret when it is
// configured, otherwise the per-process fallback.
func ResolveSecret(secret string) string {
	if s := strings.TrimSpace(secret); s != "" {
		return s
	}
	return DefaultJWTSecret
}

type header struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

// GenerateToken creates a signed JWT string for the given user
func GenerateToken(user *model.User, secret string, duration time.Duration) (string, error) {
	secret = ResolveSecret(secret)
	h := header{Alg: "HS256", Typ: "JWT"}
	hBytes, _ := json.Marshal(h)
	hB64 := base64.RawURLEncoding.EncodeToString(hBytes)

	claims := model.JWTClaims{
		UserID:   user.ID,
		Username: user.Username,
		Role:     user.Role,
		Exp:      time.Now().Add(duration).Unix(),
		Ver:      user.TokenVersion,
	}
	cBytes, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("failed to encode claims: %w", err)
	}
	cB64 := base64.RawURLEncoding.EncodeToString(cBytes)

	payload := hB64 + "." + cB64
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return payload + "." + sig, nil
}

// ParseToken parses and validates a signed JWT string
func ParseToken(tokenStr string, secret string) (*model.JWTClaims, error) {
	secret = ResolveSecret(secret)
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, errors.New("invalid token format")
	}

	payload := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	expectedSig := mac.Sum(nil)

	actualSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(expectedSig, actualSig) {
		return nil, errors.New("invalid token signature")
	}

	cBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("invalid token claims")
	}

	var claims model.JWTClaims
	if err := json.Unmarshal(cBytes, &claims); err != nil {
		return nil, fmt.Errorf("failed to parse claims: %w", err)
	}

	if claims.Exp < time.Now().Unix() {
		return nil, errors.New("token has expired")
	}

	return &claims, nil
}
