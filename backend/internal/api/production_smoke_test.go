package api

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"ziyuan-backend/internal/crawler"
	"ziyuan-backend/internal/downloader"
	"ziyuan-backend/internal/storage"
)

func TestProductionBrowser(t *testing.T) {
	browser := os.Getenv("ZIYUAN_TEST_BROWSER")
	if browser == "" {
		t.Skip("set ZIYUAN_TEST_BROWSER after building frontend/dist")
	}
	t.Chdir(filepath.Join("..", ".."))
	work := t.TempDir()
	db, err := storage.InitDB(filepath.Join(work, "test.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := db.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.DownloadDir = filepath.Join(work, "downloads")
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	manager := downloader.NewManager(db)
	defer manager.Shutdown()
	server := httptest.NewServer(SetupRouter(db, crawler.NewAggregator(db), manager))
	defer server.Close()
	get := func(path string) []byte {
		t.Helper()
		response, err := server.Client().Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("%s status %d, read error %v", path, response.StatusCode, err)
		}
		return body
	}
	if !bytes.Contains(get("/health"), []byte(`"status":"ok"`)) {
		t.Fatal("health check failed")
	}
	assets := regexp.MustCompile(`/assets/[^" ]+`).FindAll(get("/"), -1)
	if len(assets) == 0 {
		t.Fatal("no production assets found")
	}
	for _, asset := range assets {
		get(string(asset))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-background-networking", "--no-first-run", "--user-data-dir="+filepath.Join(work, "profile"), "--virtual-time-budget=2500", "--dump-dom", server.URL)
	cmd.WaitDelay = 2 * time.Second
	dom, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"<nav", "<input", "影视资源聚合搜索"} {
		if !bytes.Contains(dom, []byte(text)) {
			t.Fatalf("missing %q in rendered page", text)
		}
	}
}
