package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// TestPasswordChangeRevokesExistingTokens verifies the token_version mechanism:
// changing a password must invalidate JWTs issued before the change while a newly
// issued token keeps working.
func TestPasswordChangeRevokesExistingTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "token_version.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	user := &model.User{
		ID:           "user-token-version",
		Username:     "alice",
		PasswordHash: "old-hash",
		Role:         model.RoleUser,
		Status:       1,
	}
	if err := db.CreateUser(user); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}

	settings, _ := db.GetSettings()
	oldToken, err := auth.GenerateToken(user, settings.JWTSecret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	r := gin.New()
	r.GET("/protected", auth.RequireAuth(db, ""), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	doRequest := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	if code := doRequest(oldToken); code != http.StatusOK {
		t.Fatalf("expected old token to work before password change, got %d", code)
	}

	if err := db.UpdateUserPassword(user.ID, "new-hash"); err != nil {
		t.Fatalf("UpdateUserPassword failed: %v", err)
	}
	auth.InvalidateUserCache(user.ID)

	if code := doRequest(oldToken); code != http.StatusUnauthorized {
		t.Fatalf("expected old token to be revoked after password change, got %d", code)
	}

	freshUser, err := db.GetUserByID(user.ID)
	if err != nil {
		t.Fatalf("GetUserByID failed: %v", err)
	}
	if freshUser.TokenVersion != 1 {
		t.Fatalf("expected token_version=1 after password change, got %d", freshUser.TokenVersion)
	}

	newToken, err := auth.GenerateToken(freshUser, settings.JWTSecret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken(new) failed: %v", err)
	}
	if code := doRequest(newToken); code != http.StatusOK {
		t.Fatalf("expected new token to work after password change, got %d", code)
	}
}
