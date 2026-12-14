package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestGzipMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(GzipMiddleware())

	r.GET("/ok", func(c *gin.Context) {
		c.String(http.StatusOK, "hello world gzip test string")
	})

	r.GET("/not-modified", func(c *gin.Context) {
		c.Status(http.StatusNotModified)
	})

	r.GET("/no-content", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	// 1. Normal 200 OK with gzip requested
	t.Run("Normal 200 OK compresses payload", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/ok", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if w.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("expected Content-Encoding: gzip, got %q", w.Header().Get("Content-Encoding"))
		}

		gz, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatalf("failed to decode gzip stream: %v", err)
		}
		defer gz.Close()

		decompressed, err := io.ReadAll(gz)
		if err != nil {
			t.Fatalf("failed to read decompressed bytes: %v", err)
		}
		if string(decompressed) != "hello world gzip test string" {
			t.Fatalf("unexpected decompressed content: %s", string(decompressed))
		}
	})

	// 2. 304 Not Modified MUST NOT have Content-Encoding or Body
	t.Run("304 Not Modified preserves RFC 7230 empty body and no encoding", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/not-modified", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		if w.Code != http.StatusNotModified {
			t.Fatalf("expected 304, got %d", w.Code)
		}
		if enc := w.Header().Get("Content-Encoding"); enc != "" {
			t.Fatalf("RFC violation: 304 response should not have Content-Encoding, got %q", enc)
		}
		if w.Body.Len() != 0 {
			t.Fatalf("RFC violation: 304 response should have 0 byte body, got %d bytes: %v", w.Body.Len(), w.Body.Bytes())
		}
	})

	// 3. 204 No Content MUST NOT have Content-Encoding or Body
	t.Run("204 No Content preserves empty body", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/no-content", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", w.Code)
		}
		if enc := w.Header().Get("Content-Encoding"); enc != "" {
			t.Fatalf("RFC violation: 204 response should not have Content-Encoding, got %q", enc)
		}
		if w.Body.Len() != 0 {
			t.Fatalf("RFC violation: 204 response should have 0 byte body, got %d bytes: %v", w.Body.Len(), w.Body.Bytes())
		}
	})

	// 4. Client without Accept-Encoding: gzip receives plain text
	t.Run("Client without Accept-Encoding receives plain text", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/ok", nil)
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if enc := w.Header().Get("Content-Encoding"); enc != "" {
			t.Fatalf("expected no Content-Encoding, got %q", enc)
		}
		if !bytes.Equal(w.Body.Bytes(), []byte("hello world gzip test string")) {
			t.Fatalf("unexpected content: %s", w.Body.String())
		}
	})

	// 5. JSON responses via c.JSON() that invoke WriteHeader before Write
	t.Run("c.JSON with explicit status code compresses payload with valid gzip headers", func(t *testing.T) {
		r.GET("/json-test", func(c *gin.Context) {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "bad request error"})
		})

		req := httptest.NewRequest("GET", "/json-test", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()

		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", w.Code)
		}
		if w.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("expected Content-Encoding: gzip, got %q", w.Header().Get("Content-Encoding"))
		}

		gz, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatalf("failed to decode gzip stream: %v", err)
		}
		defer gz.Close()

		decompressed, err := io.ReadAll(gz)
		if err != nil {
			t.Fatalf("failed to read decompressed bytes: %v", err)
		}
		if !strings.Contains(string(decompressed), "bad request error") {
			t.Fatalf("unexpected decompressed content: %s", string(decompressed))
		}
	})

	// http.ServeContent (used by c.File for SPA assets) writes the status line
	// explicitly. The middleware must decide the encoding before that happens, otherwise
	// the body is gzipped while Content-Encoding was already flushed away.
	t.Run("explicit WriteHeader via c.File stays consistent", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "asset.js")
		payload := strings.Repeat("console.log('ziyuan');\n", 500)
		if err := os.WriteFile(filePath, []byte(payload), 0644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		fileRouter := gin.New()
		fileRouter.Use(GzipMiddleware())
		fileRouter.GET("/asset.js", func(c *gin.Context) {
			c.File(filePath)
		})

		srv := httptest.NewServer(fileRouter)
		defer srv.Close()

		req, err := http.NewRequest(http.MethodGet, srv.URL+"/asset.js", nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Accept-Encoding", "gzip")

		client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("request failed (body/headers disagree?): %v", err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}

		switch enc := resp.Header.Get("Content-Encoding"); enc {
		case "gzip":
			gz, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatalf("Content-Encoding says gzip but the body is not gzip: %v", err)
			}
			defer gz.Close()
			decoded, err := io.ReadAll(gz)
			if err != nil {
				t.Fatalf("decode body: %v", err)
			}
			body = decoded
		case "":
			// Uncompressed is fine, as long as the body really is the file.
		default:
			t.Fatalf("unexpected Content-Encoding %q", enc)
		}

		if string(body) != payload {
			t.Fatalf("payload mismatch: got %d bytes, want %d", len(body), len(payload))
		}
	})

	t.Run("SSE events bypass gzip compression", func(t *testing.T) {
		r.GET("/events-stream", func(c *gin.Context) {
			c.Header("Content-Type", "text/event-stream")
			c.String(http.StatusOK, "data: test-event\n\n")
		})

		req := httptest.NewRequest("GET", "/events-stream", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("expected no Content-Encoding for SSE, got %q", w.Header().Get("Content-Encoding"))
		}
	})
}

func TestGzipNegotiationAndCacheVariation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(GzipMiddleware())
	router.GET("/resource", func(c *gin.Context) {
		c.Header("Vary", "Origin")
		c.String(http.StatusOK, "payload")
	})
	for _, encoding := range []string{"gzip;q=0", "br, gzip;q=0.0", "gzip;q=0, *;q=1", "br"} {
		t.Run(encoding, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/resource", nil)
			req.Header.Set("Accept-Encoding", encoding)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if response.Header().Get("Content-Encoding") != "" || response.Body.String() != "payload" {
				t.Fatalf("compressed a response the client rejected: %v", response.Header())
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/resource", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	vary := strings.Join(response.Header().Values("Vary"), ",")
	if !strings.Contains(vary, "Origin") || !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("lost cache variation headers: %q", vary)
	}
}

func TestGzipDoesNotTransformByteRanges(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(GzipMiddleware())
	router.GET("/resource", func(c *gin.Context) {
		http.ServeContent(c.Writer, c.Request, "resource.txt", time.Time{}, strings.NewReader("0123456789"))
	})
	req := httptest.NewRequest(http.MethodGet, "/resource", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Range", "bytes=2-5")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusPartialContent || response.Body.String() != "2345" || response.Header().Get("Content-Encoding") != "" {
		t.Fatalf("byte range was transformed: status=%d headers=%v bytes=%q", response.Code, response.Header(), response.Body.Bytes())
	}
}
