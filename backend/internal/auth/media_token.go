package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// DefaultMediaTokenTTL bounds how long a signed media URL stays usable. It has to cover
// a full playback session because browsers re-issue Range requests for as long as the
// video plays, but it stays far shorter than a session token.
const DefaultMediaTokenTTL = 12 * time.Hour

// MediaClaims is the payload of a media access token. Media tokens are handed to
// <video>/hls.js through the query string, where they can leak into access logs,
// browser history and clipboard contents, so they are deliberately scoped to media
// delivery only and must never be accepted as a session credential.
type MediaClaims struct {
	UserID string `json:"uid"`
	Ver    int    `json:"ver"`
	Exp    int64  `json:"exp"`
}

func mediaSignature(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("media."))
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// GenerateMediaToken signs a short-lived, media-only token for the given user.
func GenerateMediaToken(userID string, tokenVersion int, secret string, ttl time.Duration) (string, error) {
	secret = ResolveSecret(secret)
	if ttl <= 0 {
		return "", errors.New("media token ttl must be positive")
	}
	if ttl > DefaultMediaTokenTTL {
		ttl = DefaultMediaTokenTTL
	}
	claims := MediaClaims{UserID: userID, Ver: tokenVersion, Exp: time.Now().Add(ttl).Unix()}
	cBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(cBytes)
	return payload + "." + mediaSignature(payload, secret), nil
}

// ParseMediaToken validates a media token and returns its claims.
func ParseMediaToken(tokenStr, secret string) (*MediaClaims, error) {
	secret = ResolveSecret(secret)
	parts := strings.Split(strings.TrimSpace(tokenStr), ".")
	if len(parts) != 2 {
		return nil, errors.New("invalid media token format")
	}
	expected := mediaSignature(parts[0], secret)
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return nil, errors.New("invalid media token signature")
	}
	cBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("invalid media token claims")
	}
	var claims MediaClaims
	if err := json.Unmarshal(cBytes, &claims); err != nil {
		return nil, errors.New("invalid media token claims")
	}
	if claims.UserID == "" {
		return nil, errors.New("invalid media token claims")
	}
	if claims.Exp < time.Now().Unix() {
		return nil, errors.New("media token has expired")
	}
	return &claims, nil
}
