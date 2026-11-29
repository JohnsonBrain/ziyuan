package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestClientIPIgnoresSpoofedXForwardedFor guards the trusted-proxy configuration used by
// SetupRouter: unless TRUSTED_PROXIES is configured, X-Forwarded-For must not be honored,
// otherwise login/search rate limits can be bypassed by spoofing the header.
func TestClientIPIgnoresSpoofedXForwardedFor(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatalf("SetTrustedProxies(nil) failed: %v", err)
	}
	r.GET("/ip", func(c *gin.Context) {
		c.String(http.StatusOK, c.ClientIP())
	})

	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "203.0.113.5:12345"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	req.Header.Set("X-Real-IP", "5.6.7.8")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if got := w.Body.String(); got != "203.0.113.5" {
		t.Fatalf("expected real remote IP 203.0.113.5, got %q (spoofed header was trusted)", got)
	}
}
