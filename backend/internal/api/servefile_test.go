package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// TestServeFileFallsBackToRecordedPathAfterDownloadRootChange verifies that completed
// videos stay playable after the admin switches the download directory: the stable
// relative path resolves the task and the file is served from its recorded absolute
// path, while other users are still denied.
func TestServeFileFallsBackToRecordedPathAfterDownloadRootChange(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "servefile.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	oldRoot := t.TempDir()
	settings, _ := db.GetSettings()
	settings.DownloadDir = oldRoot
	if err := db.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	owner := &model.User{ID: "owner-id", Username: "alice", PasswordHash: "x", Role: model.RoleUser, Status: 1}
	if err := db.CreateUser(owner); err != nil {
		t.Fatalf("CreateUser owner failed: %v", err)
	}
	other := &model.User{ID: "other-id", Username: "bob", PasswordHash: "x", Role: model.RoleUser, Status: 1}
	if err := db.CreateUser(other); err != nil {
		t.Fatalf("CreateUser other failed: %v", err)
	}

	absFile := filepath.Join(oldRoot, "alice", "Show", "Show - EP01.mp4")
	if err := os.MkdirAll(filepath.Dir(absFile), 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	const content = "fake-video-bytes"
	if err := os.WriteFile(absFile, []byte(content), 0644); err != nil {
		t.Fatalf("write media file failed: %v", err)
	}

	task := &model.DownloadTask{
		ID:        "task-serve",
		UserID:    owner.ID,
		Username:  owner.Username,
		Title:     "Show",
		Episode:   "EP01",
		FilePath:  absFile,
		Status:    model.StatusCompleted,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}
	stored, err := db.GetTaskByID(task.ID)
	if err != nil {
		t.Fatalf("GetTaskByID failed: %v", err)
	}
	relURL := "/downloads/" + escapeURLPath(stored.RelativePath)

	// Switch the download root to an empty directory: the relative URL must still work.
	newRoot := t.TempDir()
	settings, _ = db.GetSettings()
	settings.DownloadDir = newRoot
	if err := db.SaveSettings(settings); err != nil {
		t.Fatalf("SaveSettings new root failed: %v", err)
	}

	handler := NewDownloadHandler(db, nil)
	r := gin.New()
	r.GET("/downloads/*filepath", handler.ServeFile)

	settings, _ = db.GetSettings()
	makeToken := func(u *model.User) string {
		token, tokenErr := auth.GenerateMediaToken(u.ID, u.TokenVersion, settings.JWTSecret, time.Hour)
		if tokenErr != nil {
			t.Fatalf("GenerateMediaToken failed: %v", tokenErr)
		}
		return token
	}

	// A long-lived session JWT in the query string must NOT authenticate media requests;
	// only the short-lived ?mt= media token is accepted.
	sessionJWT, err := auth.GenerateToken(owner, settings.JWTSecret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	reqQuery := httptest.NewRequest(http.MethodGet, relURL+"?token="+sessionJWT, nil)
	wQuery := httptest.NewRecorder()
	r.ServeHTTP(wQuery, reqQuery)
	if wQuery.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for a session JWT in the query string, got %d", wQuery.Code)
	}

	// Owner can still stream the file after the root change.
	req := httptest.NewRequest(http.MethodGet, relURL+"?mt="+makeToken(owner), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for owner after root change, got %d: %s", w.Code, w.Body.String())
	}
	if w.Body.String() != content {
		t.Fatalf("unexpected body %q", w.Body.String())
	}

	// Another user must not be able to read the same relative path.
	reqOther := httptest.NewRequest(http.MethodGet, relURL+"?mt="+makeToken(other), nil)
	wOther := httptest.NewRecorder()
	r.ServeHTTP(wOther, reqOther)
	if wOther.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for other user, got %d", wOther.Code)
	}
}

func escapeURLPath(relPath string) string {
	segments := strings.Split(filepath.ToSlash(relPath), "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}
