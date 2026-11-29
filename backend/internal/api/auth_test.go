package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

func TestIsValidUsername(t *testing.T) {
	testCases := []struct {
		username string
		expected bool
	}{
		{"alice", true},
		{"bob_123", true},
		{"张三", true},
		{"追剧达人-2026", true},
		{"admin_root", true},
		{"a", false},                                                                     // too short (< 2)
		{"", false},                                                                      // empty
		{"this_is_a_username_that_is_way_too_long_exceeding_thirty_characters_limit", false}, // > 30 chars
		{"user/name", false},                                                             // path traversal character
		{"user\\name", false},                                                            // backslash
		{"../admin", false},                                                              // directory traversal
		{"user@domain", false},                                                           // disallowed symbol @
		{"user name", false},                                                             // whitespace
		{"user\nname", false},                                                            // newline
		{"test*user", false},                                                             // asterisk
	}

	for _, tc := range testCases {
		actual := IsValidUsername(tc.username)
		if actual != tc.expected {
			t.Errorf("IsValidUsername(%q) = %v, expected %v", tc.username, actual, tc.expected)
		}
	}
}

func TestSearchHandler_QueryValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	handler := NewSearchHandler(nil)
	router := gin.New()
	router.GET("/api/search", handler.Search)

	// Case 1: Empty keyword
	w1 := httptest.NewRecorder()
	req1, _ := http.NewRequest(http.MethodGet, "/api/search?wd=", nil)
	router.ServeHTTP(w1, req1)
	if w1.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for empty query, got %d", w1.Code)
	}

	// Case 2: Excessive keyword length (> 100 runes)
	longQuery := strings.Repeat("长", 101)
	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest(http.MethodGet, "/api/search?wd="+longQuery, nil)
	router.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for overlength query, got %d", w2.Code)
	}
	if !strings.Contains(w2.Body.String(), "100") {
		t.Errorf("expected response to mention 100 character limit, got: %s", w2.Body.String())
	}
}

func TestSettingsHandler_TestFFmpeg(t *testing.T) {
	gin.SetMode(gin.TestMode)

	handler := NewSettingsHandler(nil, nil)
	router := gin.New()
	router.POST("/api/settings/test-ffmpeg", handler.TestFFmpeg)

	// Case 1: Invalid nonexistent path
	w1 := httptest.NewRecorder()
	req1, _ := http.NewRequest(http.MethodPost, "/api/settings/test-ffmpeg", strings.NewReader(`{"ffmpegPath":"/nonexistent/path/to/binary_123456"}`))
	req1.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w1, req1)
	if w1.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for nonexistent ffmpeg path, got %d", w1.Code)
	}
}

func TestAuthHandler_PasswordLengthBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dbPath := filepath.Join(t.TempDir(), "test_auth.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init test db: %v", err)
	}
	defer db.Close()

	handler := NewAuthHandler(db)
	router := gin.New()
	router.POST("/api/auth/register", handler.Register)

	// Case 1: Password too short (< 6)
	w1 := httptest.NewRecorder()
	b1, _ := json.Marshal(RegisterReq{Username: "valid_user", Password: "123"})
	req1, _ := http.NewRequest(http.MethodPost, "/api/auth/register", bytes.NewReader(b1))
	req1.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w1, req1)
	if w1.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for password < 6, got %d", w1.Code)
	}

	// Case 2: Password too long (> 72, Bcrypt DoS guard)
	w2 := httptest.NewRecorder()
	b2, _ := json.Marshal(RegisterReq{Username: "valid_user2", Password: strings.Repeat("A", 73)})
	req2, _ := http.NewRequest(http.MethodPost, "/api/auth/register", bytes.NewReader(b2))
	req2.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for password > 72, got %d", w2.Code)
	}
}

func TestDownloadHandler_CreateTasksURLValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	handler := NewDownloadHandler(nil, nil)
	router := gin.New()
	// Mock middleware injecting authenticated user into context
	router.POST("/api/download/tasks", func(c *gin.Context) {
		c.Set(auth.ContextUserKey, &model.User{ID: "test-user-id", Username: "tester", Role: model.RoleUser})
		c.Next()
	}, handler.CreateTasks)

	// Case 1: Episodes with illegal schemes (e.g. javascript:, file://, relative path)
	w1 := httptest.NewRecorder()
	b1, _ := json.Marshal(BatchCreateTaskReq{
		Title:      "测试剧集",
		SourceName: "测试源",
		Episodes: []model.Episode{
			{Name: "第1集", URL: "javascript:alert(1)"},
			{Name: "第2集", URL: "file:///etc/passwd"},
			{Name: "第3集", URL: "/local/relative/path.m3u8"},
			{Name: "第4集", URL: ""},
		},
	})
	req1, _ := http.NewRequest(http.MethodPost, "/api/download/tasks", bytes.NewReader(b1))
	req1.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w1, req1)

	if w1.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for invalid episode URLs, got %d", w1.Code)
	}
	if !strings.Contains(w1.Body.String(), "http/https") {
		t.Errorf("expected response to mention http/https validation, got: %s", w1.Body.String())
	}
}

func TestAuthHandler_CaptchaAndLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dbPath := filepath.Join(t.TempDir(), "test_captcha.db")
	db, err := storage.InitDB(dbPath, "")
	if err != nil {
		t.Fatalf("failed to init test db: %v", err)
	}
	defer db.Close()

	handler := NewAuthHandler(db)
	router := gin.New()
	router.GET("/api/auth/captcha", handler.Captcha)
	router.POST("/api/auth/login", handler.Login)

	// Step 1: Request Captcha
	wCap := httptest.NewRecorder()
	reqCap, _ := http.NewRequest(http.MethodGet, "/api/auth/captcha", nil)
	router.ServeHTTP(wCap, reqCap)
	if wCap.Code != http.StatusOK {
		t.Fatalf("expected status 200 for captcha, got %d", wCap.Code)
	}

	var capResp struct {
		Code int `json:"code"`
		Data struct {
			CaptchaID  string `json:"captchaId"`
			CaptchaSvg string `json:"captchaSvg"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wCap.Body.Bytes(), &capResp); err != nil {
		t.Fatalf("failed to unmarshal captcha response: %v", err)
	}
	if capResp.Data.CaptchaID == "" || !strings.HasPrefix(capResp.Data.CaptchaSvg, "data:image/svg+xml;base64,") {
		t.Fatalf("invalid captcha data returned: %+v", capResp.Data)
	}

	// Step 2: Login with Wrong Captcha Code
	wLoginWrong := httptest.NewRecorder()
	bWrong, _ := json.Marshal(LoginReq{
		Username:    "admin",
		Password:    "admin123",
		CaptchaID:   capResp.Data.CaptchaID,
		CaptchaCode: "WRONG",
	})
	reqLoginWrong, _ := http.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(bWrong))
	reqLoginWrong.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wLoginWrong, reqLoginWrong)
	if wLoginWrong.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for wrong captcha, got %d", wLoginWrong.Code)
	}
	if !strings.Contains(wLoginWrong.Body.String(), "验证码") {
		t.Errorf("expected response to mention 验证码, got: %s", wLoginWrong.Body.String())
	}
}
