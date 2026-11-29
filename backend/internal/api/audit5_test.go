package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func newAuditDB(t *testing.T) *storage.DB {
	t.Helper()
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "audit5_api.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// AddSource is an INSERT OR REPLACE keyed by md5(api), so a duplicate used to silently
// overwrite the stored source and re-enable one the admin had disabled.
func TestAddSourceRejectsDuplicateEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newAuditDB(t)
	handler := NewSourceHandler(db, nil)
	router := gin.New()
	router.POST("/api/sources", handler.AddSource)

	post := func(name string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(model.Source{Name: name, API: "https://example.com/api.php"})
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodPost, "/api/sources", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		return w
	}

	if w := post("原始采集源"); w.Code != http.StatusOK {
		t.Fatalf("first add: expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	tsources, err := db.GetAllSources(false)
	if err != nil || len(tsources) != 1 {
		t.Fatalf("expected 1 stored source, got %d (err=%v)", len(tsources), err)
	}
	// Disable it, then try to re-add the same endpoint with a different name.
	if err := db.ToggleSource(tsources[0].ID, false); err != nil {
		t.Fatalf("ToggleSource failed: %v", err)
	}

	w := post("重复的采集源")
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate add: expected 409, got %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "已存在") {
		t.Fatalf("duplicate add message should explain the conflict, got %s", w.Body.String())
	}

	stored, err := db.GetSourceByID(tsources[0].ID)
	if err != nil || stored == nil {
		t.Fatalf("source disappeared after a rejected duplicate: %v", err)
	}
	if stored.Name != "原始采集源" {
		t.Fatalf("duplicate add must not overwrite the name, got %q", stored.Name)
	}
	if stored.Enabled {
		t.Fatalf("duplicate add must not silently re-enable a disabled source")
	}
}

// /sources/export serves the {code,message,data} envelope, so import must accept it.
func TestImportSourcesAcceptsExportEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newAuditDB(t)
	handler := NewSourceHandler(db, nil)
	router := gin.New()
	router.POST("/api/sources/import", handler.ImportSources)

	payload := `{"code":200,"message":"success","data":[{"name":"导出文件源","api":"https://example.com/exported.php"}]}`
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/sources/import", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for the export envelope, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Imported int `json:"imported"`
			Total    int `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Data.Imported != 1 || resp.Data.Total != 1 {
		t.Fatalf("expected imported=1 total=1, got %+v", resp.Data)
	}
	if sources, _ := db.GetAllSources(false); len(sources) != 1 {
		t.Fatalf("expected the imported source to be stored, got %d", len(sources))
	}
}

// Changing DownloadDir used to be allowed while pending/paused/failed tasks still pointed
// at the old root, which left orphan temp dirs the new root can never clean.
func TestSettingsBlocksDownloadDirChangeWithUnfinishedTasks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newAuditDB(t)

	oldDir := filepath.Join(t.TempDir(), "old_downloads")
	newDir := filepath.Join(t.TempDir(), "new_downloads")
	if err := db.SaveSettings(model.Settings{DownloadDir: oldDir}); err != nil {
		t.Fatalf("SaveSettings failed: %v", err)
	}

	task := &model.DownloadTask{
		ID:        "pending-task",
		UserID:    "u1",
		Title:     "测试剧集",
		Episode:   "第01集",
		SourceURL: "https://example.com/a.m3u8",
		FilePath:  filepath.Join(oldDir, "u1", "测试剧集", "第01集.mp4"),
		TempDir:   filepath.Join(oldDir, ".temp", "pending-task"),
		Status:    model.StatusPending,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	handler := NewSettingsHandler(db, nil)
	router := gin.New()
	router.POST("/api/settings", handler.UpdateSettings)
	post := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(model.Settings{DownloadDir: newDir})
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		return w
	}

	w := post()
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "未完成") {
		t.Fatalf("expected 400 mentioning unfinished tasks, got %d body=%s", w.Code, w.Body.String())
	}
	if saved, _ := db.GetSettings(); saved.DownloadDir != oldDir {
		t.Fatalf("DownloadDir must stay unchanged on rejection, got %q", saved.DownloadDir)
	}

	// Once the task is finished the change is allowed again.
	task.Status = model.StatusCompleted
	if err := db.SaveTask(task); err != nil {
		t.Fatalf("SaveTask (complete) failed: %v", err)
	}
	if w := post(); w.Code != http.StatusOK {
		t.Fatalf("expected 200 after finishing the task, got %d body=%s", w.Code, w.Body.String())
	}
	if saved, _ := db.GetSettings(); saved.DownloadDir != newDir {
		t.Fatalf("expected DownloadDir=%q, got %q", newDir, saved.DownloadDir)
	}
}
