package api

import (
	"bytes"
	"encoding/json"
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

func TestWatchHistory_CRUD(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_history.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	// Create test user
	user := &model.User{
		ID:           "test_user_1",
		Username:     "testuser",
		PasswordHash: "dummyhash",
		Role:         model.RoleUser,
		Status:       1,
	}
	if err := db.CreateUser(user); err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	settings, _ := db.GetSettings()
	token, _ := auth.GenerateToken(user, settings.JWTSecret, 24*time.Hour)

	historyHandler := NewHistoryHandler(db)
	router := gin.New()
	group := router.Group("/api/history")
	group.Use(auth.RequireAuth(db, ""))
	{
		group.GET("", historyHandler.GetHistory)
		group.GET("/item", historyHandler.GetVideoHistory)
		group.POST("", historyHandler.SaveHistory)
		group.DELETE("/:id", historyHandler.DeleteHistory)
		group.DELETE("", historyHandler.ClearHistory)
	}

	// 1. Save history item
	payload := model.WatchHistory{
		VideoTitle:      "三体",
		EpisodeName:     "第01集",
		SourceName:      "量子资源",
		ProgressSeconds: 345.5,
		DurationSeconds: 2700,
		Poster:          "https://example.com/poster.jpg",
	}
	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/history", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body: %s", w.Code, w.Body.String())
	}

	// 2. Query history item by video title
	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest(http.MethodGet, "/api/history/item?title=三体", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(w2, req2)

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body: %s", w2.Code, w2.Body.String())
	}

	var res2 struct {
		Code int                   `json:"code"`
		Data []*model.WatchHistory `json:"data"`
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if len(res2.Data) != 1 || res2.Data[0].ProgressSeconds != 345.5 {
		t.Fatalf("expected 1 history item with 345.5s progress, got: %+v", res2.Data)
	}

	// 3. Upsert with updated progress
	payload.ProgressSeconds = 890.0
	body3, _ := json.Marshal(payload)
	w3 := httptest.NewRecorder()
	req3, _ := http.NewRequest(http.MethodPost, "/api/history", bytes.NewReader(body3))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(w3, req3)

	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 on update, got %d", w3.Code)
	}

	// Verify updated progress
	hist, err := db.GetVideoWatchHistory(user.ID, "三体", "")
	if err != nil || len(hist) != 1 || hist[0].ProgressSeconds != 890.0 {
		t.Fatalf("expected updated progress to 890.0, got: %+v, err: %v", hist, err)
	}
}

func TestDB_BatchUpdateTaskProgress(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_batch_progress.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	// Insert 3 download tasks
	tasks := []*model.DownloadTask{
		{ID: "task_1", Title: "剧集A", Episode: "第1集", Status: model.StatusDownloading, Progress: 10.0},
		{ID: "task_2", Title: "剧集A", Episode: "第2集", Status: model.StatusDownloading, Progress: 20.0},
		{ID: "task_3", Title: "剧集A", Episode: "第3集", Status: model.StatusDownloading, Progress: 30.0},
	}
	if err := db.BatchSaveTasks(tasks); err != nil {
		t.Fatalf("BatchSaveTasks failed: %v", err)
	}

	// Update metrics in batch
	tasks[0].Progress = 65.5
	tasks[0].DownloadedSegments = 65
	tasks[1].Progress = 88.0
	tasks[1].DownloadedSegments = 88
	tasks[2].Status = model.StatusCompleted
	tasks[2].Progress = 100.0

	if err := db.BatchUpdateTaskProgress(tasks); err != nil {
		t.Fatalf("BatchUpdateTaskProgress failed: %v", err)
	}

	// Verify persistence
	t1, _ := db.GetTaskByID("task_1")
	if t1 == nil || t1.Progress != 65.5 || t1.DownloadedSegments != 65 {
		t.Errorf("task_1 progress mismatch: %+v", t1)
	}

	t3, _ := db.GetTaskByID("task_3")
	if t3 == nil || t3.Status != model.StatusCompleted || t3.Progress != 100.0 {
		t.Errorf("task_3 completed mismatch: %+v", t3)
	}
}

func TestWatchHistory_DeduplicationAndCleanup(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_dedup_history.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init db: %v", err)
	}
	defer db.Close()

	user := &model.User{
		ID:           "test_user_dedup",
		Username:     "dedupuser",
		PasswordHash: "dummyhash",
		Role:         model.RoleUser,
		Status:       1,
	}
	if err := db.CreateUser(user); err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	settings, _ := db.GetSettings()
	token, _ := auth.GenerateToken(user, settings.JWTSecret, 24*time.Hour)

	historyHandler := NewHistoryHandler(db)
	router := gin.New()
	group := router.Group("/api/history")
	group.Use(auth.RequireAuth(db, ""))
	{
		group.GET("", historyHandler.GetHistory)
		group.GET("/item", historyHandler.GetVideoHistory)
		group.POST("", historyHandler.SaveHistory)
		group.DELETE("/:id", historyHandler.DeleteHistory)
	}

	// 1. Record Episode 1 of "三体"
	ep1 := model.WatchHistory{
		VideoTitle:      "三体",
		EpisodeName:     "第01集",
		SourceName:      "线路A",
		ProgressSeconds: 120,
		DurationSeconds: 2700,
	}
	b1, _ := json.Marshal(ep1)
	w1 := httptest.NewRecorder()
	r1, _ := http.NewRequest(http.MethodPost, "/api/history", bytes.NewReader(b1))
	r1.Header.Set("Content-Type", "application/json")
	r1.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("save ep1 failed: %d", w1.Code)
	}

	time.Sleep(20 * time.Millisecond) // Ensure distinct timestamp

	// 2. Record Episode 2 of "三体"
	ep2 := model.WatchHistory{
		VideoTitle:      "三体",
		EpisodeName:     "第02集",
		SourceName:      "线路A",
		ProgressSeconds: 350,
		DurationSeconds: 2700,
	}
	b2, _ := json.Marshal(ep2)
	w2 := httptest.NewRecorder()
	r2, _ := http.NewRequest(http.MethodPost, "/api/history", bytes.NewReader(b2))
	r2.Header.Set("Content-Type", "application/json")
	r2.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("save ep2 failed: %d", w2.Code)
	}

	time.Sleep(20 * time.Millisecond) // Ensure distinct timestamp

	// 3. Record Episode 1 of "狂飙"
	ep3 := model.WatchHistory{
		VideoTitle:      "狂飙",
		EpisodeName:     "第01集",
		SourceName:      "线路B",
		ProgressSeconds: 600,
		DurationSeconds: 2800,
	}
	b3, _ := json.Marshal(ep3)
	w3 := httptest.NewRecorder()
	r3, _ := http.NewRequest(http.MethodPost, "/api/history", bytes.NewReader(b3))
	r3.Header.Set("Content-Type", "application/json")
	r3.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(w3, r3)
	if w3.Code != http.StatusOK {
		t.Fatalf("save ep3 failed: %d", w3.Code)
	}

	// 4. Query deduplicated history list
	wList := httptest.NewRecorder()
	rList, _ := http.NewRequest(http.MethodGet, "/api/history", nil)
	rList.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(wList, rList)
	if wList.Code != http.StatusOK {
		t.Fatalf("get history list failed: %d", wList.Code)
	}

	var resList struct {
		Code int                   `json:"code"`
		Data []*model.WatchHistory `json:"data"`
	}
	if err := json.Unmarshal(wList.Body.Bytes(), &resList); err != nil {
		t.Fatalf("unmarshal list failed: %v", err)
	}

	// Expect exactly 2 entries: "狂飙" and "三体", deduplicated!
	if len(resList.Data) != 2 {
		t.Fatalf("expected 2 deduplicated records, got %d: %+v", len(resList.Data), resList.Data)
	}

	if resList.Data[0].VideoTitle != "狂飙" {
		t.Errorf("expected first item to be '狂飙', got '%s'", resList.Data[0].VideoTitle)
	}

	if resList.Data[1].VideoTitle != "三体" || resList.Data[1].EpisodeName != "第02集" {
		t.Errorf("expected second item to be '三体' '第02集', got '%s' '%s'", resList.Data[1].VideoTitle, resList.Data[1].EpisodeName)
	}

	// 5. Query specific drama history: should still return all episodes for player progress tracking
	wDrama := httptest.NewRecorder()
	rDrama, _ := http.NewRequest(http.MethodGet, "/api/history/item?title=三体", nil)
	rDrama.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(wDrama, rDrama)
	if wDrama.Code != http.StatusOK {
		t.Fatalf("get drama history failed: %d", wDrama.Code)
	}

	var resDrama struct {
		Code int                   `json:"code"`
		Data []*model.WatchHistory `json:"data"`
	}
	if err := json.Unmarshal(wDrama.Body.Bytes(), &resDrama); err != nil {
		t.Fatalf("unmarshal drama failed: %v", err)
	}
	if len(resDrama.Data) != 2 {
		t.Fatalf("expected 2 episodes preserved for '三体', got %d", len(resDrama.Data))
	}

	for episode, want := range map[string]string{"第01集": "第01集", "EP02": "第02集", "第三集": "", "花絮": ""} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/history/item?title=三体&episode="+episode, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(w, r)
		var result struct{ Data []model.WatchHistory }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || result.Data == nil {
			t.Fatalf("episode %s: %d %s", episode, w.Code, w.Body.String())
		}
		if want == "" && len(result.Data) != 0 || want != "" && (len(result.Data) != 1 || result.Data[0].EpisodeName != want) {
			t.Fatalf("episode %s: got %+v, want %q", episode, result.Data, want)
		}
	}

	// 6. Delete "三体" using the card's ID
	santiID := resList.Data[1].ID
	wDel := httptest.NewRecorder()
	rDel, _ := http.NewRequest(http.MethodDelete, "/api/history/"+santiID, nil)
	rDel.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(wDel, rDel)
	if wDel.Code != http.StatusOK {
		t.Fatalf("delete history failed: %d", wDel.Code)
	}

	// Verify "三体" is completely removed from history list
	wList2 := httptest.NewRecorder()
	rList2, _ := http.NewRequest(http.MethodGet, "/api/history", nil)
	rList2.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(wList2, rList2)
	var resList2 struct {
		Code int                   `json:"code"`
		Data []*model.WatchHistory `json:"data"`
	}
	json.Unmarshal(wList2.Body.Bytes(), &resList2)
	if len(resList2.Data) != 1 || resList2.Data[0].VideoTitle != "狂飙" {
		t.Fatalf("expected only '狂飙' after deleting '三体', got %+v", resList2.Data)
	}

	// Verify all episodes of "三体" are purged from detail lookup
	wDrama2 := httptest.NewRecorder()
	rDrama2, _ := http.NewRequest(http.MethodGet, "/api/history/item?title=三体", nil)
	rDrama2.Header.Set("Authorization", "Bearer "+token)
	router.ServeHTTP(wDrama2, rDrama2)
	var resDrama2 struct {
		Code int                   `json:"code"`
		Data []*model.WatchHistory `json:"data"`
	}
	json.Unmarshal(wDrama2.Body.Bytes(), &resDrama2)
	if len(resDrama2.Data) != 0 {
		t.Fatalf("expected 0 episodes for '三体' after deletion, got %d", len(resDrama2.Data))
	}
}
