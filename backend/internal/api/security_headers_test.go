package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

// The same process serves the SPA bundle and the JSON API, so the policy has to differ
// per route: a 'none' policy on a document would blank the whole app.
func TestContentSecurityPolicyByRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "test.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	mgr := downloader.NewManager(db)

	baseDir := t.TempDir()
	oldWd, _ := os.Getwd()
	defer func() { _ = os.Chdir(oldWd) }()
	if err := os.Chdir(baseDir); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}

	tmpDist := filepath.Join(baseDir, "frontend", "dist")
	if err := os.MkdirAll(filepath.Join(tmpDist, "assets"), 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDist, "index.html"), []byte("<!doctype html><title>spa</title>"), 0644); err != nil {
		t.Fatalf("WriteFile index failed: %v", err)
	}

	r := SetupRouter(db, nil, mgr)

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	spaCSP := get("/").Header().Get("Content-Security-Policy")
	if !strings.Contains(spaCSP, "script-src 'self'") || strings.Contains(spaCSP, "default-src 'none'") {
		t.Fatalf("SPA document must get the app policy, got %q", spaCSP)
	}
	if !strings.Contains(spaCSP, "worker-src 'self' blob:") {
		t.Errorf("SPA policy must allow blob workers (hls.js), got %q", spaCSP)
	}

	apiCSP := get("/api/does-not-exist").Header().Get("Content-Security-Policy")
	if !strings.Contains(apiCSP, "default-src 'none'") {
		t.Errorf("API responses must get the strict policy, got %q", apiCSP)
	}

	if got := get("/downloads/does-not-exist.mp4").Header().Get("Content-Security-Policy"); got != "" {
		t.Errorf("media responses must not carry a document policy, got %q", got)
	}
}
