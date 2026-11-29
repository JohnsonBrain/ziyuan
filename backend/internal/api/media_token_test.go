package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// mediaTestEnv builds a download handler with one owner, one other user and one
// playable file under the download root.
func mediaTestEnv(t *testing.T) (*storage.DB, *DownloadHandler, *model.User, *model.User, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "media.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	root := t.TempDir()
	settings, _ := db.GetSettings()
	settings.DownloadDir = root
	if err := db.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	owner := &model.User{ID: "owner-id", Username: "alice", PasswordHash: "x", Role: model.RoleUser, Status: 1}
	other := &model.User{ID: "other-id", Username: "bob", PasswordHash: "x", Role: model.RoleUser, Status: 1}
	for _, u := range []*model.User{owner, other} {
		if err := db.CreateUser(u); err != nil {
			t.Fatalf("CreateUser %s failed: %v", u.Username, err)
		}
	}

	// Files live under the owner's *username* directory (see ServeFile's ownership check).
	relPath := filepath.Join(owner.Username, "Show", "Show - EP01.mp4")
	absPath := filepath.Join(root, relPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(absPath, []byte("media-bytes"), 0644); err != nil {
		t.Fatalf("write media file failed: %v", err)
	}

	return db, NewDownloadHandler(db, nil), owner, other, "/downloads/" + escapeURLPath(relPath)
}

func TestServeFileAcceptsMediaToken(t *testing.T) {
	db, handler, owner, other, relURL := mediaTestEnv(t)

	settings, _ := db.GetSettings()
	secret := settings.JWTSecret
	if secret == "" {
		secret = auth.DefaultJWTSecret
	}

	r := gin.New()
	r.GET("/downloads/*filepath", handler.ServeFile)

	mediaToken, err := auth.GenerateMediaToken(owner.ID, owner.TokenVersion, secret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateMediaToken failed: %v", err)
	}

	// The owner can stream with the media token.
	req := httptest.NewRequest(http.MethodGet, relURL+"?mt="+mediaToken, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with media token, got %d: %s", w.Code, w.Body.String())
	}

	// Another user must not be able to reuse the owner's media token path.
	otherToken, err := auth.GenerateMediaToken(other.ID, other.TokenVersion, secret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateMediaToken for other failed: %v", err)
	}
	reqOther := httptest.NewRequest(http.MethodGet, relURL+"?mt="+otherToken, nil)
	wOther := httptest.NewRecorder()
	r.ServeHTTP(wOther, reqOther)
	if wOther.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for other user's media token, got %d", wOther.Code)
	}

	// Garbage and expired media tokens are rejected.
	reqBad := httptest.NewRequest(http.MethodGet, relURL+"?mt=not-a-token", nil)
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid media token, got %d", wBad.Code)
	}

	if _, err := auth.GenerateMediaToken(owner.ID, owner.TokenVersion, secret, -time.Minute); err == nil {
		t.Fatal("GenerateMediaToken must reject a non-positive ttl")
	}
	// Forge a correctly signed but already expired token (same wire format as the signer).
	expiredPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"uid":"` + owner.ID + `","ver":0,"exp":1}`))
	expiredMAC := hmac.New(sha256.New, []byte(secret))
	expiredMAC.Write([]byte("media." + expiredPayload))
	expired := expiredPayload + "." + base64.RawURLEncoding.EncodeToString(expiredMAC.Sum(nil))
	reqExpired := httptest.NewRequest(http.MethodGet, relURL+"?mt="+expired, nil)
	wExpired := httptest.NewRecorder()
	r.ServeHTTP(wExpired, reqExpired)
	if wExpired.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired media token, got %d", wExpired.Code)
	}

	// A media token must not be accepted as a session credential, and vice versa.
	sessionToken, err := auth.GenerateToken(owner, secret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	if _, err := auth.ParseToken(mediaToken, secret); err == nil {
		t.Fatal("media token must not validate as a session token")
	}
	if _, err := auth.ParseMediaToken(sessionToken, secret); err == nil {
		t.Fatal("session token must not validate as a media token")
	}
}

func TestMediaTokenHandlerIssuesUsableToken(t *testing.T) {
	db, handler, owner, _, relURL := mediaTestEnv(t)

	r := gin.New()
	r.GET("/api/download/media-token", func(c *gin.Context) {
		c.Set(auth.ContextUserKey, owner)
	}, handler.MediaToken)
	r.GET("/downloads/*filepath", handler.ServeFile)

	req := httptest.NewRequest(http.MethodGet, "/api/download/media-token", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var payload struct {
		Code int `json:"code"`
		Data struct {
			Token     string `json:"token"`
			ExpiresIn int    `json:"expiresIn"`
			ExpiresAt int64  `json:"expiresAt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if payload.Code != 200 || payload.Data.Token == "" {
		t.Fatalf("unexpected response body: %s", w.Body.String())
	}
	if payload.Data.ExpiresIn != int(auth.DefaultMediaTokenTTL.Seconds()) {
		t.Fatalf("unexpected expiresIn %d", payload.Data.ExpiresIn)
	}

	settings, _ := db.GetSettings()
	secret := settings.JWTSecret
	if secret == "" {
		secret = auth.DefaultJWTSecret
	}
	claims, err := auth.ParseMediaToken(payload.Data.Token, secret)
	if err != nil {
		t.Fatalf("ParseMediaToken failed: %v", err)
	}
	if claims.UserID != owner.ID {
		t.Fatalf("expected user %s, got %s", owner.ID, claims.UserID)
	}

	// The issued token actually streams the file.
	reqFile := httptest.NewRequest(http.MethodGet, relURL+"?mt="+payload.Data.Token, nil)
	wFile := httptest.NewRecorder()
	r.ServeHTTP(wFile, reqFile)
	if wFile.Code != http.StatusOK {
		t.Fatalf("expected 200 streaming with issued token, got %d", wFile.Code)
	}
}
