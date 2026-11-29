package auth

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type captchaItem struct {
	code      string
	expiresAt time.Time
}

// CaptchaStore provides in-memory thread-safe storage and verification for login captchas
type CaptchaStore struct {
	mu    sync.RWMutex
	items map[string]captchaItem
	ttl   time.Duration
}

// NewCaptchaStore creates a captcha store with automated periodic expired item eviction
func NewCaptchaStore(ttl time.Duration) *CaptchaStore {
	store := &CaptchaStore{
		items: make(map[string]captchaItem),
		ttl:   ttl,
	}

	go func() {
		ticker := time.NewTicker(2 * time.Minute)
		for range ticker.C {
			store.cleanup()
		}
	}()

	return store
}

func (s *CaptchaStore) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, item := range s.items {
		if now.After(item.expiresAt) {
			delete(s.items, id)
		}
	}
}

// Generate creates a 4-character random code, stores it with TTL, and generates an SVG data URL
func (s *CaptchaStore) Generate() (string, string) {
	code := randomCaptchaCode(4)
	id := uuid.New().String()

	s.mu.Lock()
	// Prevent unbound memory growth in case of massive floods
	if len(s.items) > 2000 {
		for k := range s.items {
			delete(s.items, k)
			if len(s.items) <= 1000 {
				break
			}
		}
	}
	s.items[id] = captchaItem{
		code:      code,
		expiresAt: time.Now().Add(s.ttl),
	}
	s.mu.Unlock()

	return id, generateCaptchaSVG(code)
}

// Verify validates a captcha code (case-insensitive) and consumes it immediately (single use)
func (s *CaptchaStore) Verify(id, inputCode string) bool {
	id = strings.TrimSpace(id)
	inputCode = strings.TrimSpace(inputCode)
	if id == "" || inputCode == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	item, exists := s.items[id]
	if !exists {
		return false
	}

	// Always delete immediately regardless of match to prevent replay attacks
	delete(s.items, id)

	if time.Now().After(item.expiresAt) {
		return false
	}

	return strings.EqualFold(item.code, inputCode)
}

// DefaultCaptchaStore is the global instance with 3-minute validity
var DefaultCaptchaStore = NewCaptchaStore(3 * time.Minute)

func randomCaptchaCode(length int) string {
	// Excluding easily confused characters 0, O, 1, I
	const chars = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	b := make([]byte, length)
	for i := range b {
		idx, _ := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		b[i] = chars[idx.Int64()]
	}
	return string(b)
}

func generateCaptchaSVG(code string) string {
	colors := []string{"#818cf8", "#38bdf8", "#34d399", "#f472b6", "#fbbf24", "#a78bfa"}
	var charsSVG strings.Builder

	for i, ch := range code {
		colorIdx, _ := rand.Int(rand.Reader, big.NewInt(int64(len(colors))))
		color := colors[colorIdx.Int64()]

		// Random angle between -15 and +15 degrees
		angleRand, _ := rand.Int(rand.Reader, big.NewInt(31))
		angle := int(angleRand.Int64()) - 15

		// Random y jitter between 24 and 28
		yRand, _ := rand.Int(rand.Reader, big.NewInt(5))
		y := 24 + int(yRand.Int64())

		x := 14 + i*23

		charsSVG.WriteString(fmt.Sprintf(
			`<text x="%d" y="%d" font-family="'Consolas', 'Courier New', monospace, sans-serif" font-size="22" font-weight="900" fill="%s" transform="rotate(%d, %d, %d)" letter-spacing="2">%c</text>`,
			x, y, color, angle, x, y, ch,
		))
	}

	// Dynamic bezier noise curves to hinder OCR while maintaining human readability
	noise1Y1, _ := rand.Int(rand.Reader, big.NewInt(30))
	noise1Y2, _ := rand.Int(rand.Reader, big.NewInt(30))
	noise2Y1, _ := rand.Int(rand.Reader, big.NewInt(30))
	noise2Y2, _ := rand.Int(rand.Reader, big.NewInt(30))

	svg := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" width="112" height="38" viewBox="0 0 112 38" style="background:#090d16; border-radius:8px; border:1px solid #1e293b; user-select:none;">`+
			`<path d="M 0 %d Q 56 %d 112 %d" stroke="#312e81" stroke-width="1.5" fill="none" opacity="0.6"/>`+
			`<path d="M 0 %d Q 56 %d 112 %d" stroke="#0e7490" stroke-width="1.2" stroke-dasharray="3 2" fill="none" opacity="0.5"/>`+
			`%s`+
			`</svg>`,
		noise1Y1.Int64()+4, noise1Y2.Int64()+4, noise2Y1.Int64()+4,
		noise2Y2.Int64()+4, noise1Y1.Int64()+4, noise2Y1.Int64()+4,
		charsSVG.String(),
	)

	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
}
