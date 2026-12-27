package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func newValidationTestServer(t *testing.T, user *model.User) (*gin.Engine, *storage.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "validation.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.CreateUser(user); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}

	historyHandler := NewHistoryHandler(db)
	// The merge handler validates every task before it touches the manager, which is why
	// a nil manager is enough here.
	downloadHandler := NewDownloadHandler(db, nil)

	r := gin.New()
	apiGroup := r.Group("/api", func(c *gin.Context) {
		c.Set(auth.ContextUserKey, user)
		c.Next()
	})
	apiGroup.GET("/download/tasks", downloadHandler.GetTasks)
	apiGroup.GET("/download/playlist", downloadHandler.GetPlaylist)
	apiGroup.POST("/history", historyHandler.SaveHistory)
	apiGroup.DELETE("/history/:id", historyHandler.DeleteHistory)
	apiGroup.POST("/downloads/merge-episodes", downloadHandler.MergeEpisodes)

	return r, db
}

func validationUser() *model.User {
	return &model.User{
		ID:           "validation-user",
		Username:     "validationuser",
		PasswordHash: "hash",
		Role:         model.RoleUser,
		Status:       1,
	}
}

func sendJSON(t *testing.T, r *gin.Engine, method, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeData(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response body %q: %v", w.Body.String(), err)
	}
	return envelope.Data
}

// A progress tick is upserted on every player update, so oversized strings and impossible
// progress values must be rejected or clamped instead of being stored verbatim.
func TestSaveHistoryBoundsClientPayload(t *testing.T) {
	r, _ := newValidationTestServer(t, validationUser())

	w := sendJSON(t, r, http.MethodPost, "/api/history", map[string]any{
		"videoTitle":  strings.Repeat("长", maxHistoryTitleLen+1),
		"episodeName": "第01集",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("oversized title: got status %d body %s, want 400", w.Code, w.Body.String())
	}

	w = sendJSON(t, r, http.MethodPost, "/api/history", map[string]any{
		"videoTitle":      "测试剧",
		"episodeName":     "第01集",
		"progressSeconds": 9999,
		"durationSeconds": 120,
		"poster":          "https://example.com/p.jpg",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("valid payload: got status %d body %s, want 200", w.Code, w.Body.String())
	}
	if got := decodeData(t, w)["progressSeconds"].(float64); got != 120 {
		t.Fatalf("progressSeconds = %v, want it clamped to the duration 120", got)
	}
}

func TestBatchActionRequiresUnambiguousSelection(t *testing.T) {
	user := validationUser()
	db := newAuditDB(t)
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = t.TempDir()
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	manager := downloader.NewManager(db)
	t.Cleanup(manager.Shutdown)
	r := gin.New()
	r.POST("/batch", func(c *gin.Context) {
		c.Set(auth.ContextUserKey, user)
		NewDownloadHandler(db, manager).BatchAction(c)
	})
	for _, id := range []string{"a", "b"} {
		task := &model.DownloadTask{ID: id, UserID: user.ID, Status: model.StatusCompleted}
		if err := db.SaveTask(task); err != nil {
			t.Fatal(err)
		}
	}
	for _, payload := range []map[string]any{
		{"action": "delete"},
		{"action": "delete", "taskIds": []string{}},
		{"action": "delete", "taskIds": nil},
		{"action": "pause", "taskIds": []string{}},
		{"action": "retry", "taskIds": nil},
	} {
		w := sendJSON(t, r, http.MethodPost, "/batch", payload)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%v returned %d", payload, w.Code)
		}
	}
	for _, id := range []string{"a", "b"} {
		if _, err := db.GetTaskByID(id); err != nil {
			t.Fatalf("lost task %s: %v", id, err)
		}
	}
	for _, payload := range []map[string]any{
		{"action": "pause"},
		{"action": "delete", "taskIds": []string{"a"}},
	} {
		if w := sendJSON(t, r, http.MethodPost, "/batch", payload); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
	}
	if tasks, err := db.GetTasksByUser(user.ID); err != nil || len(tasks) != 1 || tasks[0].ID != "b" {
		t.Fatalf("unexpected remaining tasks %v, %v", tasks, err)
	}
	w := sendJSON(t, r, http.MethodPost, "/batch?status=completed", map[string]any{"action": "delete", "taskIds": []string{}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty selection with status returned %d", w.Code)
	}
	w = sendJSON(t, r, http.MethodPost, "/batch?status=completed", map[string]any{"action": "delete"})
	if w.Code != http.StatusOK || decodeData(t, w)["affected"] != float64(1) {
		t.Fatalf("explicit status: %s", w.Body.String())
	}
}

func TestDeleteHistoryReturns404ForUnknownRecord(t *testing.T) {
	r, _ := newValidationTestServer(t, validationUser())

	w := sendJSON(t, r, http.MethodDelete, "/api/history/does-not-exist", map[string]any{})
	if w.Code != http.StatusNotFound {
		t.Fatalf("got status %d body %s, want 404", w.Code, w.Body.String())
	}
}

func TestMergeEpisodesRequiresOneSeries(t *testing.T) {
	user := validationUser()
	r, db := newValidationTestServer(t, user)

	tasks := []*model.DownloadTask{
		{ID: "merge-a1", UserID: user.ID, Username: user.Username, Title: "剧集A", Episode: "第01集", Status: model.StatusCompleted, SourceURL: "https://example.com/a1.m3u8"},
		{ID: "merge-a2", UserID: user.ID, Username: user.Username, Title: "剧集A", Episode: "第02集", Status: model.StatusCompleted, SourceURL: "https://example.com/a2.m3u8"},
		{ID: "merge-b1", UserID: user.ID, Username: user.Username, Title: "剧集B", Episode: "第01集", Status: model.StatusCompleted, SourceURL: "https://example.com/b1.m3u8"},
	}
	for _, task := range tasks {
		if err := db.SaveTask(task); err != nil {
			t.Fatalf("SaveTask(%s) failed: %v", task.ID, err)
		}
	}

	w := sendJSON(t, r, http.MethodPost, "/api/downloads/merge-episodes", map[string]any{
		"title":   "剧集A",
		"taskIds": []string{"merge-a1", "merge-b1"},
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("mixed series: got status %d body %s, want 400", w.Code, w.Body.String())
	}

	w = sendJSON(t, r, http.MethodPost, "/api/downloads/merge-episodes", map[string]any{
		"title":   "剧集A",
		"taskIds": []string{"merge-a1", "missing-task"},
	})
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing task: got status %d body %s, want 404", w.Code, w.Body.String())
	}

	for _, request := range []MergeEpisodesReq{
		{Title: "剧集B", TaskIDs: []string{"merge-a1", "merge-a2"}},
		{Title: "剧集A", TaskIDs: []string{"merge-a1", "merge-a1"}},
	} {
		response := sendJSON(t, r, http.MethodPost, "/api/downloads/merge-episodes", request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid merge %+v: got %d, want 400", request, response.Code)
		}
	}
}

func TestTaskPageOrdering(t *testing.T) {
	user := validationUser()
	r, db := newValidationTestServer(t, user)
	for i, id := range []string{"b", "a", "c"} {
		task := &model.DownloadTask{ID: id, CreatedAt: time.Unix(100, 0), UserID: user.ID, Status: model.StatusFailed, TotalBytes: []int64{2, 2, 1}[i], Progress: float64(i), SpeedBytesSec: int64(i)}
		if err := db.SaveTask(task); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string]string{
		"sortBy=size&order=asc&page=1": "c",
		"sortBy=size&order=asc&page=2": "a",
		"sortBy=size&order=asc&page=3": "b",
		"sortBy=progress&order=desc":   "c",
		"sortBy=speed&order=asc":       "b",
		"sortBy=createdAt&order=asc":   "a",
		"sortBy=unknown&order=asc":     "c",
	} {
		w := sendJSON(t, r, http.MethodGet, "/api/download/tasks?limit=1&status=failed&"+query, nil)
		var response struct{ Data storage.TaskPage }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		page := response.Data
		if page.Total != 3 || page.Counts.Failed != 3 || len(page.Tasks) != 1 || page.Tasks[0].ID != want {
			t.Fatalf("%s: want %s, got %s", query, want, w.Body.String())
		}
	}
	w := sendJSON(t, r, http.MethodGet, "/api/download/tasks?limit=9999&page=-1", nil)
	data := decodeData(t, w)
	if data["page"] != float64(1) || data["limit"] != float64(500) {
		t.Fatal(data)
	}
}

func TestPlaylistIncludesEntireSeriesForCurrentUser(t *testing.T) {
	user := validationUser()
	r, db := newValidationTestServer(t, user)
	var tasks []*model.DownloadTask
	for i := range 301 {
		name := fmt.Sprintf("episode-%d", i)
		tasks = append(tasks, &model.DownloadTask{ID: name, Episode: name, Title: "Show", UserID: user.ID, Status: model.StatusCompleted, RelativePath: name + ".mp4"})
	}
	tasks = append(tasks,
		&model.DownloadTask{ID: "other", UserID: "other", Title: "Show", Status: model.StatusCompleted, RelativePath: "other.mp4"},
		&model.DownloadTask{ID: "similar", UserID: user.ID, Title: "Show 2", Status: model.StatusCompleted, RelativePath: "similar.mp4"},
		&model.DownloadTask{ID: "failed", UserID: user.ID, Title: "Show", Status: model.StatusFailed, RelativePath: "failed.mp4"})
	if err := db.BatchSaveTasks(tasks); err != nil {
		t.Fatal(err)
	}
	w := sendJSON(t, r, http.MethodGet, "/api/download/playlist?title=Show&user_id=other", nil)
	var response struct{ Data []storage.PlaylistEntry }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Data) != 301 {
		t.Fatalf("playlist length %d, status %d", len(response.Data), w.Code)
	}
	for _, e := range response.Data {
		if !strings.HasPrefix(e.ID, "episode-") || e.RelativePath != e.ID+".mp4" {
			t.Fatalf("unexpected entry %+v", e)
		}
	}
}
