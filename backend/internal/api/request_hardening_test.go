package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func newHardeningTestServer(t *testing.T) (*gin.Engine, string, *storage.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "hardening.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	admin := &model.User{
		ID:           "hardening-admin",
		Username:     "hardeningadmin",
		PasswordHash: "hash",
		Role:         model.RoleAdmin,
		Status:       1,
	}
	if err := db.CreateUser(admin); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings failed: %v", err)
	}
	token, err := auth.GenerateToken(admin, settings.JWTSecret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	sourceHandler := NewSourceHandler(db, nil)
	adminHandler := NewAdminHandler(db, nil)

	r := gin.New()
	r.Use(BodySizeLimit())
	apiGroup := r.Group("/api")

	sources := apiGroup.Group("/sources")
	sources.Use(auth.RequireAuth(db, model.RoleAdmin))
	sources.PUT("/:id/toggle", sourceHandler.ToggleSource)
	sources.DELETE("/:id", sourceHandler.DeleteSource)
	sources.POST("/import", sourceHandler.ImportSources)

	adminGroup := apiGroup.Group("/admin")
	adminGroup.Use(auth.RequireAuth(db, model.RoleAdmin))
	adminGroup.GET("/users", adminHandler.GetUsers)

	return r, token, db
}

// A body cap has to apply before decoding: login and register are unauthenticated and
// used to buffer whatever a client sent.
func TestBodySizeLimitCapsRegularButNotImportRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)

	readBody := func(c *gin.Context) {
		if _, err := io.ReadAll(c.Request.Body); err != nil {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "too large"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "ok"})
	}
	r := gin.New()
	r.Use(BodySizeLimit())
	r.POST("/api/auth/login", readBody)
	r.POST("/api/sources/import", readBody)

	oversized := strings.Repeat("a", defaultMaxBodyBytes+1024)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(oversized))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("login: expected oversized body to be rejected, got %d", w.Code)
	}

	// The import endpoint keeps a larger cap because a full source list is legitimately
	// bigger than a normal API payload.
	req = httptest.NewRequest(http.MethodPost, "/api/sources/import", strings.NewReader(oversized))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("import: expected the larger cap to accept the body, got %d", w.Code)
	}
}

// The ?token= fallback let a session JWT travel in the URL (proxy logs, history,
// Referer). Only the Authorization header may authenticate API requests now.
func TestQueryTokenNoLongerAuthenticates(t *testing.T) {
	r, token, _ := newHardeningTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/users?token="+token, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for a token in the query string, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected the Authorization header to authenticate, got %d", w.Code)
	}
}

func TestSourceMutationsReturn404ForMissingSource(t *testing.T) {
	r, token, db := newHardeningTestServer(t)

	call := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	if code := call(http.MethodPut, "/api/sources/does-not-exist/toggle", `{"enabled":false}`); code != http.StatusNotFound {
		t.Errorf("toggle: expected 404 for a missing source, got %d", code)
	}
	if code := call(http.MethodDelete, "/api/sources/does-not-exist", ""); code != http.StatusNotFound {
		t.Errorf("delete: expected 404 for a missing source, got %d", code)
	}

	src := &model.Source{ID: "real-source", Name: "真实源", API: "https://example.com/api.php/provide/vod/", Enabled: true}
	if err := db.AddSource(*src); err != nil {
		t.Fatalf("AddSource failed: %v", err)
	}
	if code := call(http.MethodPut, "/api/sources/real-source/toggle", `{"enabled":false}`); code != http.StatusOK {
		t.Errorf("toggle: expected 200 for an existing source, got %d", code)
	}
	if code := call(http.MethodDelete, "/api/sources/real-source", ""); code != http.StatusOK {
		t.Errorf("delete: expected 200 for an existing source, got %d", code)
	}
}

func TestImportSourcesRejectsOversizedList(t *testing.T) {
	r, token, _ := newHardeningTestServer(t)

	items := make([]string, 0, maxImportSources+1)
	for i := 0; i <= maxImportSources; i++ {
		items = append(items, fmt.Sprintf(`{"id":"s%d","name":"源%d","api":"https://example.com/%d"}`, i, i, i))
	}
	body := "[" + strings.Join(items, ",") + "]"

	req := httptest.NewRequest(http.MethodPost, "/api/sources/import", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for %d imported sources, got %d", len(items), w.Code)
	}
}
