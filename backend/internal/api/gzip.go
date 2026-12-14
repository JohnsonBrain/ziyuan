package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

type gzipWriter struct {
	gin.ResponseWriter
	writer         *gzip.Writer
	shouldCompress bool
	headerWritten  bool
}

func acceptsGzip(header string) bool {
	var wildcardQuality float64
	wildcardFound := false
	for _, coding := range strings.Split(header, ",") {
		parts := strings.Split(coding, ";")
		name := strings.TrimSpace(parts[0])
		quality := 1.0
		for _, parameter := range parts[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(parameter), "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil || parsed < 0 || parsed > 1 {
					quality = 0
				} else {
					quality = parsed
				}
				break
			}
		}
		if strings.EqualFold(name, "gzip") {
			return quality > 0
		}
		if name == "*" {
			wildcardQuality, wildcardFound = quality, true
		}
	}
	return wildcardFound && wildcardQuality > 0
}

func addVaryHeader(header http.Header, value string) {
	for _, vary := range header.Values("Vary") {
		for _, existing := range strings.Split(vary, ",") {
			if strings.TrimSpace(existing) == "*" || strings.EqualFold(strings.TrimSpace(existing), value) {
				return
			}
		}
	}
	header.Add("Vary", value)
}

func (g *gzipWriter) initGzip() {
	if g.headerWritten {
		return
	}
	g.headerWritten = true

	status := g.Status()
	if status == http.StatusNotModified || status == http.StatusNoContent || status == http.StatusPartialContent {
		g.shouldCompress = false
		return
	}

	if g.Header().Get("Content-Encoding") != "" {
		g.shouldCompress = false
		return
	}

	if strings.Contains(g.Header().Get("Content-Disposition"), "attachment") {
		g.shouldCompress = false
		return
	}

	if strings.Contains(g.Header().Get("Content-Type"), "text/event-stream") {
		g.shouldCompress = false
		return
	}

	g.shouldCompress = true
	g.Header().Set("Content-Encoding", "gzip")
	addVaryHeader(g.Header(), "Accept-Encoding")
	g.Header().Del("Content-Length")
}

func (g *gzipWriter) WriteString(s string) (int, error) {
	g.initGzip()
	if g.shouldCompress {
		return g.writer.Write([]byte(s))
	}
	return g.ResponseWriter.WriteString(s)
}

func (g *gzipWriter) Write(data []byte) (int, error) {
	g.initGzip()
	if g.shouldCompress {
		return g.writer.Write(data)
	}
	return g.ResponseWriter.Write(data)
}

func (g *gzipWriter) WriteHeader(code int) {
	if g.headerWritten {
		return
	}
	if code == http.StatusNotModified || code == http.StatusNoContent || code == http.StatusPartialContent {
		g.shouldCompress = false
		g.headerWritten = true
		if code != http.StatusPartialContent {
			g.Header().Del("Content-Encoding")
		}
		g.ResponseWriter.WriteHeader(code)
		return
	}
	// Decide the encoding here, while the header block is still mutable. Flushing the
	// status line first and running initGzip() on the next Write (the old behaviour)
	// emitted gzip bytes whose Content-Encoding header had already been discarded by
	// net/http, corrupting every response that writes its header explicitly, e.g.
	// http.ServeContent (c.File) or c.Stream.
	g.initGzip()
	g.headerWritten = true
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Flush() {
	if g.shouldCompress && g.writer != nil {
		_ = g.writer.Flush()
	}
	g.ResponseWriter.Flush()
}

// GzipMiddleware dynamically compresses JSON, HTML, and asset responses with gzip,
// while strictly respecting HTTP/1.1 RFC 7230/7234 standards for 304 Not Modified and 204 No Content.
func GzipMiddleware() gin.HandlerFunc {
	pool := sync.Pool{
		New: func() interface{} {
			gz, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return gz
		},
	}

	return func(c *gin.Context) {
		// Bypass static video streaming, database backups, and Server-Sent Events (SSE)
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/downloads/") || strings.HasPrefix(path, "/api/admin/backup") || strings.Contains(path, "/events") || strings.Contains(path, "/stream") || strings.Contains(c.Request.Header.Get("Accept"), "text/event-stream") {
			c.Next()
			return
		}
		if c.Request.Method == http.MethodHead || c.Request.Header.Get("Range") != "" {
			c.Next()
			return
		}

		addVaryHeader(c.Writer.Header(), "Accept-Encoding")
		if !acceptsGzip(strings.Join(c.Request.Header.Values("Accept-Encoding"), ",")) {
			c.Next()
			return
		}

		gz := pool.Get().(*gzip.Writer)
		defer pool.Put(gz)
		gz.Reset(c.Writer)

		gw := &gzipWriter{
			ResponseWriter: c.Writer,
			writer:         gz,
			shouldCompress: false,
			headerWritten:  false,
		}

		defer func() {
			if gw.shouldCompress && gw.headerWritten {
				_ = gz.Close()
			} else {
				gz.Reset(io.Discard)
			}
		}()

		c.Writer = gw
		c.Next()
	}
}
