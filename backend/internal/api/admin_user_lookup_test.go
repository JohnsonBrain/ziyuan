package api

import (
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
