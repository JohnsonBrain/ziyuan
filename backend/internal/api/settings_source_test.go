package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func TestSettingsHandler_BoundaryGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_settings.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	handler := NewSettingsHandler(db, nil)
	router := gin.New()
	router.POST("/api/settings", handler.UpdateSettings)

	// Test out-of-boundary settings:
	// MaxConcurrentTasks: 99 -> clamp to 20
	// MaxThreadsPerTask: 0 -> fallback to 8
	// MinFreeDiskGB: -5 -> fallback to 1
	// MaxDownloadSpeedMB: -10 -> clamp to 0
	// DownloadDir: "   ./custom_downloads   " -> trimmed to "./custom_downloads"
	payload := model.Settings{
		DownloadDir:        "   ./custom_downloads   ",
		MaxConcurrentTasks: 99,
		MaxThreadsPerTask:  0,
		MinFreeDiskGB:      -5,
		MaxDownloadSpeedMB: -10,
	}
	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body: %s", w.Code, w.Body.String())
	}

	saved, err := db.GetSettings()
	if err != nil {
		t.Fatalf("failed to read settings from db: %v", err)
	}

	if saved.MaxConcurrentTasks != 20 {
		t.Errorf("expected MaxConcurrentTasks clamped to 20, got %d", saved.MaxConcurrentTasks)
	}
	if saved.MaxThreadsPerTask != 8 {
		t.Errorf("expected MaxThreadsPerTask fallback to 8, got %d", saved.MaxThreadsPerTask)
	}
	if saved.MinFreeDiskGB != 1 {
		t.Errorf("expected MinFreeDiskGB fallback to 1, got %d", saved.MinFreeDiskGB)
	}
	if saved.MaxDownloadSpeedMB != 0 {
		t.Errorf("expected MaxDownloadSpeedMB clamped to 0, got %f", saved.MaxDownloadSpeedMB)
	}
	if saved.DownloadDir != "./custom_downloads" {
		t.Errorf("expected DownloadDir trimmed to './custom_downloads', got %q", saved.DownloadDir)
	}
}

func TestSourceHandler_Validation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_sources.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	handler := NewSourceHandler(db, nil)
	router := gin.New()
	router.POST("/api/sources", handler.AddSource)

	testCases := []struct {
		name         string
		source       model.Source
		expectedCode int
	}{
		{
			name:         "Empty name",
			source:       model.Source{Name: "   ", API: "https://example.com/api"},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Empty API",
			source:       model.Source{Name: "测试源", API: "   "},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Invalid Scheme",
			source:       model.Source{Name: "测试源", API: "ftp://example.com/api"},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Relative URL with no host",
			source:       model.Source{Name: "测试源", API: "/api.php"},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "Valid HTTP source",
			source:       model.Source{Name: "测试源 1", API: "http://example.com/api.php"},
			expectedCode: http.StatusOK,
		},
		{
			name:         "Valid HTTPS source with spaces to trim",
			source:       model.Source{Name: "  测试源 2  ", API: "  https://example.com/api.php  "},
			expectedCode: http.StatusOK,
		},
		{
			name:         "SSRF Loopback IPv4",
			source:       model.Source{Name: "回环地址", API: "http://127.0.0.1:8080/api.php"},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "SSRF Localhost domain",
			source:       model.Source{Name: "Localhost测试", API: "http://localhost:3000/api"},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "SSRF Private Class C IP",
			source:       model.Source{Name: "局域网测试", API: "http://192.168.1.100/api.php"},
			expectedCode: http.StatusBadRequest,
		},
		{
			name:         "SSRF Cloud Metadata IP",
			source:       model.Source{Name: "云元数据探测", API: "http://169.254.169.254/latest"},
			expectedCode: http.StatusBadRequest,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(tc.source)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/api/sources", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(w, req)

			if w.Code != tc.expectedCode {
				t.Errorf("[%s] expected status %d, got %d, body: %s", tc.name, tc.expectedCode, w.Code, w.Body.String())
			}
		})
	}
}

func TestSettingsHandler_TestDirectory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewSettingsHandler(nil, nil)
	router := gin.New()
	router.POST("/api/settings/test-dir", handler.TestDirectory)

	tmpDir := t.TempDir()
	validSubDir := filepath.Join(tmpDir, "downloads_test_folder")

	reqBody, _ := json.Marshal(TestDirectoryReq{Directory: validSubDir})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/settings/test-dir", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for valid directory, got %d, body: %s", w.Code, w.Body.String())
	}

	var res struct {
		Code int `json:"code"`
		Data struct {
			Valid bool `json:"valid"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if !res.Data.Valid {
		t.Errorf("expected valid=true for writable dir, got false")
	}
}

func TestSourceHandler_ImportSources_EnabledDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_import_sources.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	handler := NewSourceHandler(db, nil)
	router := gin.New()
	router.POST("/api/sources/import", handler.ImportSources)

	// Case 1: Importing sources where "enabled" is omitted should default to enabled: true
	payload := `[
		{"name": "源A", "api": "https://source-a.com/inc/api.php"},
		{"name": "源B", "api": "https://source-b.com/inc/api.php", "enabled": false}
	]`
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/sources/import", bytes.NewReader([]byte(payload)))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	sources, err := db.GetAllSources(false)
	if err != nil {
		t.Fatalf("failed to get sources: %v", err)
	}

	var srcA, srcB *model.Source
	for i := range sources {
		if sources[i].Name == "源A" {
			srcA = &sources[i]
		}
		if sources[i].Name == "源B" {
			srcB = &sources[i]
		}
	}

	if srcA == nil || !srcA.Enabled {
		t.Errorf("expected 源A to default to enabled=true, got: %+v", srcA)
	}
	if srcB == nil || srcB.Enabled {
		t.Errorf("expected 源B to preserve specified enabled=false, got: %+v", srcB)
	}

	// Case 2: Re-importing 源B without specifying "enabled" should PRESERVE its existing enabled=false state
	reimportPayload := `[
		{"name": "源B更新", "api": "https://source-b.com/inc/api.php"}
	]`
	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest(http.MethodPost, "/api/sources/import", bytes.NewReader([]byte(reimportPayload)))
	req2.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w2, req2)

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 on reimport, got %d: %s", w2.Code, w2.Body.String())
	}

	sourcesAfter, _ := db.GetAllSources(false)
	for i := range sourcesAfter {
		if sourcesAfter[i].API == "https://source-b.com/inc/api.php" {
			if sourcesAfter[i].Enabled {
				t.Errorf("expected existing disabled source to remain disabled when enabled is omitted, got true")
			}
			if sourcesAfter[i].Name != "源B更新" {
				t.Errorf("expected name to be updated, got %s", sourcesAfter[i].Name)
			}
		}
	}
}
