package api

import (
	"encoding/json"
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

// Admin user mutations used to answer 200 for IDs that do not exist, so the UI
// reported success while nothing changed. Every entry point must 404 instead.
func TestAdminUserMutationsReturn404ForMissingUser(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := storage.InitDB(filepath.Join(t.TempDir(), "admin_lookup.db"), "")
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	admin := &model.User{
		ID:           "admin-lookup",
		Username:     "rootadmin",
		PasswordHash: "hash",
		Role:         model.RoleAdmin,
		Status:       1,
	}
	if err := db.CreateUser(admin); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	settings, _ := db.GetSettings()
	token, err := auth.GenerateToken(admin, settings.JWTSecret, time.Hour)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	h := NewAdminHandler(db, nil)
	r := gin.New()
	group := r.Group("/api/admin")
	group.Use(auth.RequireAuth(db, model.RoleAdmin))
	group.PUT("/users/:id/status", h.UpdateUserStatus)
	group.PUT("/users/:id/role", h.UpdateUserRole)
	group.PUT("/users/:id/reset-password", h.ResetUserPassword)
	group.DELETE("/users/:id", h.DeleteUser)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPut, "/api/admin/users/does-not-exist/status", `{"status":0}`},
		{http.MethodPut, "/api/admin/users/does-not-exist/role", `{"role":"user"}`},
		{http.MethodPut, "/api/admin/users/does-not-exist/reset-password", `{"newPassword":"abcdef"}`},
		{http.MethodDelete, "/api/admin/users/does-not-exist", ""},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s: expected 404 for a missing user, got %d", tc.method, tc.path, w.Code)
		}
	}
}

func TestAdminUserStatusRequiresExplicitValue(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "status.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.CreateUser(&model.User{ID: "target", Username: "target", Role: model.RoleUser, Status: 1}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.PUT("/users/:id/status", NewAdminHandler(db, nil).UpdateUserStatus)
	update := func(body string) int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/users/target/status", strings.NewReader(body)))
		return w.Code
	}
	for _, tc := range []struct {
		body         string
		code, status int
	}{
		{`{}`, 400, 1}, {`{"status":null}`, 400, 1}, {`{"status":-1}`, 400, 1}, {`{"status":2}`, 400, 1},
		{`{"status":0}`, 200, 0}, {`{"status":1}`, 200, 1},
	} {
		code := update(tc.body)
		user, err := db.GetUserByID("target")
		if err != nil || user == nil {
			t.Fatalf("read target: %v", err)
		}
		if code != tc.code || user.Status != tc.status {
			t.Errorf("%s: HTTP %d, stored status %d", tc.body, code, user.Status)
		}
	}
	db.Close()
	if code := update(`{"status":0}`); code != 500 {
		t.Errorf("database error: got HTTP %d", code)
	}
}

func TestAdminListUsersPageAndLegacyResponse(t *testing.T) {
	db, err := storage.InitDB(filepath.Join(t.TempDir(), "users.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	created := time.Now()
	for _, name := range []string{"Test_乙", "Test_甲", "TestA乙"} {
		if err := db.CreateUser(&model.User{ID: name, Username: name, Role: model.RoleUser, Status: 1, CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
	}
	r := gin.New()
	r.GET("/users", NewAdminHandler(db, nil).GetUsers)
	get := func(query string, code int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/users"+query, nil))
		if w.Code != code {
			t.Fatalf("%s returned %d: %s", query, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var legacy struct{ Data []model.User }
	if err := json.Unmarshal(get("", 200), &legacy); err != nil || len(legacy.Data) != 4 {
		t.Fatalf("legacy response: %+v %v", legacy, err)
	}
	for _, q := range []string{"?page=0", "?pageSize=-1", "?pageSize=101", "?page=xyz", "?role=unknown"} {
		get(q, 400)
	}
	read := func(q string) storage.UserPage {
		t.Helper()
		var response struct{ Data storage.UserPage }
		if err := json.Unmarshal(get(q, 200), &response); err != nil {
			t.Fatal(err)
		}
		return response.Data
	}
	q := "?pageSize=1&role=user&q=+tEsT_+"
	first := read(q)
	last := read(q + "&page=999999")
	if first.Total != 2 || first.Page != 1 || first.PageSize != 1 || len(first.Users) != 1 || first.Users[0].Username != "Test_乙" || last.Page != 2 || len(last.Users) != 1 || last.Users[0].Username != "Test_甲" {
		t.Fatalf("pages: %+v %+v", first, last)
	}
	if first.Counts["all"] != 4 || first.Counts["admin"] != 1 || first.Counts["user"] != 3 {
		t.Fatalf("counts: %v", first.Counts)
	}
	if empty := read("?q=%25"); empty.Total != 0 || empty.Page != 1 || empty.Users == nil || len(empty.Users) != 0 {
		t.Fatalf("empty: %+v", empty)
	}
	if err := db.DeleteUser("Test_甲"); err != nil {
		t.Fatal(err)
	}
	if after := read(q + "&page=2"); after.Page != 1 || len(after.Users) != 1 || after.Total != 1 {
		t.Fatalf("after deletion: %+v", after)
	}
}
