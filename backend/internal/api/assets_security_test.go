package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func TestAssetsPathTraversalSecurity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "test.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	mgr := downloader.NewManager(db)

	// Create temporary frontend/dist structure
	baseDir, err := os.MkdirTemp("", "zy_assets_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	oldWd, _ := os.Getwd()
	defer os.RemoveAll(baseDir)
	defer func() { _ = os.Chdir(oldWd) }()
	_ = os.Chdir(baseDir)

	tmpDist := filepath.Join(baseDir, "frontend", "dist")
	tmpAssets := filepath.Join(tmpDist, "assets")
	if err := os.MkdirAll(tmpAssets, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	secretFile := filepath.Join(baseDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("super-secret-data"), 0644); err != nil {
		t.Fatalf("WriteFile secret failed: %v", err)
	}

	bundleFile := filepath.Join(tmpAssets, "index-12345.js")
	if err := os.WriteFile(bundleFile, []byte("console.log('bundle');"), 0644); err != nil {
		t.Fatalf("WriteFile bundle failed: %v", err)
	}

	r := SetupRouter(db, nil, mgr)

	// 1. Valid asset request should succeed with 200
	reqValid := httptest.NewRequest(http.MethodGet, "/assets/index-12345.js", nil)
	wValid := httptest.NewRecorder()
	r.ServeHTTP(wValid, reqValid)
	if wValid.Code != http.StatusOK {
		t.Errorf("expected 200 for valid asset, got %d", wValid.Code)
	}

	// 2. Directory traversal request trying to escape assets directory should be blocked (403 Forbidden)
	reqTraversal := httptest.NewRequest(http.MethodGet, "/assets/../../secret.txt", nil)
	wTraversal := httptest.NewRecorder()
	r.ServeHTTP(wTraversal, reqTraversal)
	if wTraversal.Code != http.StatusForbidden && wTraversal.Code != http.StatusNotFound {
		t.Errorf("expected 403 or 404 for traversal, got %d with body: %s", wTraversal.Code, wTraversal.Body.String())
	}
	if wTraversal.Body.String() == "super-secret-data" {
		t.Fatalf("CRITICAL: arbitrary file content leaked via /assets/*filepath traversal!")
	}
}
