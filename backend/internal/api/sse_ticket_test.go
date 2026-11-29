package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestSSETicketIsSingleUse(t *testing.T) {
	ticket, expiresAt, err := issueSSETicket("user-1", 3)
	if err != nil {
		t.Fatalf("issueSSETicket failed: %v", err)
	}
	if ticket == "" {
		t.Fatal("expected a non-empty ticket")
	}
	if ttl := time.Until(expiresAt); ttl <= 0 || ttl > sseTicketTTL {
		t.Fatalf("unexpected ticket TTL: %v", ttl)
	}

	userID, tokenVersion, ok := consumeSSETicket(ticket)
	if !ok || userID != "user-1" || tokenVersion != 3 {
		t.Fatalf("unexpected redemption result: ok=%v user=%q ver=%d", ok, userID, tokenVersion)
	}

	if _, _, ok := consumeSSETicket(ticket); ok {
		t.Fatal("ticket was accepted twice; it must be single-use")
	}
}

func TestSSETicketRejectsExpiredUnknownAndEmptyValues(t *testing.T) {
	sseTicketStore.Lock()
	sseTicketStore.tickets["expired-ticket"] = sseTicket{
		userID:       "user-2",
		tokenVersion: 0,
		expiresAt:    time.Now().Add(-time.Second),
	}
	sseTicketStore.Unlock()

	for _, ticket := range []string{"", "unknown-ticket", "expired-ticket"} {
		if _, _, ok := consumeSSETicket(ticket); ok {
			t.Fatalf("ticket %q must not authenticate", ticket)
		}
	}
}

// The SSE endpoint must not accept the long-lived session JWT in its query string any
// more: that is exactly the credential leak the ticket handshake removed.
func TestStreamEventsRejectsSessionTokenInQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &DownloadHandler{}
	r.GET("/api/download/events", h.StreamEvents)

	for _, target := range []string{
		"/api/download/events",
		"/api/download/events?token=some-session-jwt",
		"/api/download/events?ticket=bogus-ticket",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d", target, w.Code)
		}
	}
}
