package api

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"

	"ziyuan-backend/internal/auth"

	"github.com/gin-gonic/gin"
)

// sseTicketTTL bounds how long an issued event ticket can be redeemed. EventSource
// cannot send an Authorization header, so the stream used to carry the 12h session
// JWT in its query string, where every reverse-proxy access log recorded it. A
// single-use ticket is worthless a minute after issuance, even if it is logged.
const sseTicketTTL = 60 * time.Second

// maxPendingSSETickets caps the in-memory ticket store so a ticket minting loop
// (or simply many users opening tabs) cannot grow it without bound.
const maxPendingSSETickets = 5000

type sseTicket struct {
	userID       string
	tokenVersion int
	expiresAt    time.Time
}

var sseTicketStore = struct {
	sync.Mutex
	tickets map[string]sseTicket
}{tickets: make(map[string]sseTicket)}

// issueSSETicket creates a random, single-use credential bound to a user session.
func issueSSETicket(userID string, tokenVersion int) (string, time.Time, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, err
	}
	ticket := hex.EncodeToString(buf)
	expiresAt := time.Now().Add(sseTicketTTL)

	sseTicketStore.Lock()
	defer sseTicketStore.Unlock()
	if len(sseTicketStore.tickets) >= maxPendingSSETickets {
		now := time.Now()
		for k, v := range sseTicketStore.tickets {
			if now.After(v.expiresAt) {
				delete(sseTicketStore.tickets, k)
			}
		}
	}
	sseTicketStore.tickets[ticket] = sseTicket{userID: userID, tokenVersion: tokenVersion, expiresAt: expiresAt}
	return ticket, expiresAt, nil
}

// consumeSSETicket redeems a ticket exactly once. Unknown, expired and replayed
// tickets all report false so the caller cannot probe which failure occurred.
func consumeSSETicket(ticket string) (string, int, bool) {
	if ticket == "" {
		return "", 0, false
	}
	sseTicketStore.Lock()
	defer sseTicketStore.Unlock()
	entry, ok := sseTicketStore.tickets[ticket]
	if !ok {
		return "", 0, false
	}
	delete(sseTicketStore.tickets, ticket)
	if time.Now().After(entry.expiresAt) {
		return "", 0, false
	}
	return entry.userID, entry.tokenVersion, true
}

// IssueEventTicket mints the short-lived credential the SSE stream authenticates with.
func (h *DownloadHandler) IssueEventTicket(c *gin.Context) {
	currentUser := auth.GetCurrentUser(c)
	if currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "请先登录"})
		return
	}

	ticket, expiresAt, err := issueSSETicket(currentUser.ID, currentUser.TokenVersion)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "签发事件订阅凭据失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data": gin.H{
			"ticket":    ticket,
			"expiresIn": int(sseTicketTTL.Seconds()),
			"expiresAt": expiresAt.Unix(),
		},
	})
}
