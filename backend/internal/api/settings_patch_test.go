package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"ziyuan-backend/internal/model"

	"github.com/gin-gonic/gin"
)

func TestSettingsPatchMergesConcurrentEdits(t *testing.T) {
	db := newAuditDB(t)
	original, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	handler := NewSettingsHandler(db, nil)
	router.PATCH("/settings", handler.UpdateSettings)
	router.PUT("/settings", handler.UpdateSettings)
	send := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/settings", strings.NewReader(body)))
		return w
	}
	var wg sync.WaitGroup
	for _, body := range []string{
		`{"allowRegistration":false}`, `{"minFreeDiskGB":0}`, `{"maxDownloadSpeedMB":12.375}`,
		`{"maxConcurrentTasks":19,"enableFFmpeg":false}`,
	} {
		wg.Go(func() {
			w := send(http.MethodPatch, body)
			var result struct {
				Data model.Settings `json:"data"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Data.JWTSecret != "******" {
				t.Errorf("invalid response to %s, status %d", body, w.Code)
			}
		})
	}
	wg.Wait()
	want := original
	want.AllowRegistration = false
	want.EnableFFmpeg = false
	want.MinFreeDiskGB = 0
	want.MaxConcurrentTasks = 19
	want.MaxDownloadSpeedMB = 12.375
	if got, err := db.GetSettings(); err != nil || got != want {
		t.Fatalf("lost a settings edit: %v", err)
	}
	for _, body := range []string{"null", "{}", `{"enableFFmpeg":null}`, `{"maxDownloadSpeedMB":"2"}`, `{"unknown":true,"allowRegistration":true}`, `{"jwtSecret":"******"}`} {
		if w := send(http.MethodPatch, body); w.Code != 400 {
			t.Errorf("status %d for %s", w.Code, body)
		}
	}
	if w := send(http.MethodPut, `{"jwtSecret":"******","maxDownloadSpeedMB":0}`); w.Code != 200 {
		t.Fatalf("legacy save returned %d", w.Code)
	}
	want.MaxDownloadSpeedMB = 0
	if got, err := db.GetSettings(); err != nil || got != want {
		t.Fatalf("legacy save changed unrelated fields: %v", err)
	}
}

func TestSettingsProbesRejectInvalidBodies(t *testing.T) {
	handler := NewSettingsHandler(nil, nil)
	router := gin.New()
	router.POST("/dir", handler.TestDirectory)
	router.POST("/ffmpeg", handler.TestFFmpeg)
	for _, path := range []string{"/dir", "/ffmpeg"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader("{")))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d", path, w.Code)
		}
	}
}
